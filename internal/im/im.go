// Package im 把审批变成聊天里的一次点击。
//
// 这里放与厂商无关的部分：卡片内容、按钮负载的编解码、文本兜底指令、
// 「这个会话最近推过哪条审批」。飞书协议细节在 feishu.go，本文件不依赖
// 任何 IM SDK，便于单测。
package im

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/kennethfan/jiaoag/internal/domain"
)

// ActionApprove / ActionDeny 是按钮负载里的动作名。
//
// 不用 decision 原文（allow_once / deny）当动作名：动作是「按钮语义」，
// 将来加「本会话内都批准」只需加一个动作，裁决值仍由这里映射。
const (
	ActionApprove = "approve"
	ActionDeny    = "deny"
)

// 文本兜底的指令：手机上点按钮失败时，回复这两个数字即可。
const (
	TextApprove = "1"
	TextDeny    = "2"
)

// Item 指向一条审批及其所属会话。
type Item struct {
	ApprovalID string
	SessionID  string
}

// Handler 接收用户在 IM 里的裁决。decision 已是 domain 的裁决值。
type Handler func(ctx context.Context, item Item, decision domain.Decision) error

// Card 是推给 IM 的一条审批卡片。
type Card struct {
	ApprovalID string
	SessionID  string
	TaskID     string
	Kind       domain.ApprovalKind
	Tool       string
	Summary    string
	Reason     string
	DetailURL  string // 可空：没配 public_url 时为空
	DetailPath string // 可空：相对路径，供知道主机名的一方自己拼
}

// CardFor 把一次审批请求翻译成卡片。
//
// summary 只挑「人判断要不要批」所需的那一点信息：写入看路径、命令看整条
// 命令、外部工具看工具名与参数。diff 正文与完整 argv 留在网页里——聊天窗口
// 放不下，也不该把代码内容复制到第三方服务器上。
func CardFor(p domain.ApprovalRequestedPayload, sessionID, taskID, detailURL, detailPath string) Card {
	c := Card{
		ApprovalID: string(p.ApprovalID),
		SessionID:  sessionID,
		TaskID:     taskID,
		Kind:       p.Kind,
		Tool:       p.Tool,
		Reason:     p.Reason,
		DetailURL:  detailURL,
		DetailPath: detailPath,
	}
	switch p.Kind {
	case domain.ApprovalDiff:
		c.Summary = p.Path
	case domain.ApprovalCommand:
		if p.Shell != "" {
			c.Summary = p.Shell
		} else {
			c.Summary = strings.Join(p.Command, " ")
		}
	default:
		c.Summary = p.Tool
		if len(p.Args) > 0 {
			c.Summary = strings.TrimSpace(c.Summary + " " + string(p.Args))
		}
	}
	return c
}

// KindTitle 是卡片标题里的动作名。
func KindTitle(kind domain.ApprovalKind) string {
	switch kind {
	case domain.ApprovalDiff:
		return "写文件"
	case domain.ApprovalCommand:
		return "执行命令"
	case domain.ApprovalExternal:
		return "外部工具"
	default:
		return "审批"
	}
}

// Content 返回飞书 interactive 消息的 content 字段（卡片 JSON 的字符串）。
func Content(c Card) (string, error) {
	data, err := CardJSON(c)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// CardJSON 生成飞书卡片 JSON。
//
// 三个按钮：批准一次 / 拒绝 / 查看详情（后者只在这条卡片有可用链接时出现）。
// 没有链接却给按钮，点下去是 404——比没有更糟。
func CardJSON(c Card) ([]byte, error) {
	value := func(action string) map[string]string {
		return map[string]string{
			"jiaoag":      action,
			"approval_id": c.ApprovalID,
			"session_id":  c.SessionID,
		}
	}
	buttons := []any{
		button{Tag: "button", Text: text{Tag: "plain_text", Content: "批准一次"},
			Type: "primary", Value: value(ActionApprove)},
		button{Tag: "button", Text: text{Tag: "plain_text", Content: "拒绝"},
			Type: "danger", Value: value(ActionDeny)},
	}
	if link := detailLink(c); link != "" {
		buttons = append(buttons, button{Tag: "button", Text: text{Tag: "plain_text", Content: "查看详情"},
			Type: "default", URL: link})
	}

	elements := []any{
		div{Tag: "div", Fields: []divField{
			{IsShort: true, Text: text{Tag: "lark_md", Content: "**会话**\n" + clip(c.SessionID, 48)}},
			{IsShort: true, Text: text{Tag: "lark_md", Content: "**任务**\n" + clip(c.TaskID, 48)}},
		}},
		div{Tag: "div", Text: &text{Tag: "lark_md", Content: "**" + labelFor(c) + "**\n" + clip(code(c.Summary), 600)}},
	}
	if reason := strings.TrimSpace(c.Reason); reason != "" {
		elements = append(elements, div{Tag: "div",
			Text: &text{Tag: "lark_md", Content: "**为什么问**\n" + clip(reason, 400)}})
	}
	elements = append(elements,
		action{Tag: "action", Actions: buttons},
		note{Tag: "note", Elements: []text{{Tag: "plain_text",
			Content: "也可直接回复 " + TextApprove + " 批准 / " + TextDeny + " 拒绝（作用于最近一条审批）"}}},
	)

	card := cardBody{
		Config:   cardConfig{WideScreenMode: true},
		Header:   cardHeader{Template: "orange", Title: text{Tag: "plain_text", Content: "待审批 · " + KindTitle(c.Kind)}},
		Elements: elements,
	}
	return json.Marshal(card)
}

// detailLink 选出可点击的详情地址：绝对链接优先，其次相对路径。
//
// 相对路径在这里不可点（浏览器不知道主机名），所以只有绝对链接才给按钮；
// 相对路径仍会保留在 Card.DetailPath 里，供别的通道使用。
func detailLink(c Card) string {
	if u := strings.TrimSpace(c.DetailURL); u != "" {
		return u
	}
	return ""
}

func labelFor(c Card) string {
	switch c.Kind {
	case domain.ApprovalCommand:
		return "命令"
	case domain.ApprovalExternal:
		return "工具"
	default:
		return "目标"
	}
}

// code 给路径/命令套一层行内代码，避免被当成卡片文本里的样式标签。
func code(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "（无）"
	}
	return "`" + strings.ReplaceAll(s, "`", "'") + "`"
}

// clip 按 rune 截断，避免把一张卡片撑过 IM 的大小限制。
func clip(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

// ParseValue 解析按钮回调里的 value。
func ParseValue(value map[string]any) (Item, domain.Decision, error) {
	get := func(key string) string {
		if v, ok := value[key]; ok {
			if s, ok := v.(string); ok {
				return strings.TrimSpace(s)
			}
		}
		return ""
	}
	item := Item{ApprovalID: get("approval_id"), SessionID: get("session_id")}
	if item.ApprovalID == "" {
		return Item{}, "", fmt.Errorf("审批按钮缺少 approval_id")
	}
	if item.SessionID == "" {
		return Item{}, "", fmt.Errorf("审批按钮缺少 session_id")
	}
	switch get("jiaoag") {
	case ActionApprove:
		return item, domain.DecisionAllowOnce, nil
	case ActionDeny:
		return item, domain.DecisionDeny, nil
	default:
		return Item{}, "", fmt.Errorf("未知的审批动作 %q", get("jiaoag"))
	}
}

// ParseText 解析文本兜底指令。只认单个数字，避免把正常聊天内容误当裁决。
func ParseText(s string) (domain.Decision, bool) {
	switch strings.TrimSpace(s) {
	case TextApprove:
		return domain.DecisionAllowOnce, true
	case TextDeny:
		return domain.DecisionDeny, true
	default:
		return "", false
	}
}

// Pending 记住每个会话最近推送的那条审批，供文本兜底使用。
//
// 只留一条：手机上「回复 1」必须指向明确的对象，保留多条会让人不知道自己
// 批的是哪一个。真实的多条待办去 TUI 或网页看。
type Pending struct {
	mu    sync.Mutex
	items map[string]Item
}

// NewPending 构造空表。
func NewPending() *Pending { return &Pending{items: make(map[string]Item)} }

// Set 记下这个会话最近的一条审批。
func (p *Pending) Set(chatID string, item Item) {
	if p == nil || chatID == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.items == nil {
		p.items = make(map[string]Item)
	}
	p.items[chatID] = item
}

// Get 取出这个会话最近的审批。
func (p *Pending) Get(chatID string) (Item, bool) {
	if p == nil {
		return Item{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	item, ok := p.items[chatID]
	return item, ok
}

// Forget 忘掉这个会话的待办（裁决后调用）。
func (p *Pending) Forget(chatID string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.items, chatID)
}

// ---- 飞书卡片的 JSON 结构 ----

type cardBody struct {
	Config   cardConfig `json:"config"`
	Header   cardHeader `json:"header"`
	Elements []any      `json:"elements"`
}

type cardConfig struct {
	WideScreenMode bool `json:"wide_screen_mode"`
}

type cardHeader struct {
	Template string `json:"template"`
	Title    text   `json:"title"`
}

type text struct {
	Tag     string `json:"tag"`
	Content string `json:"content"`
}

type div struct {
	Tag    string     `json:"tag"`
	Text   *text      `json:"text,omitempty"`
	Fields []divField `json:"fields,omitempty"`
}

type divField struct {
	IsShort bool `json:"is_short"`
	Text    text `json:"text"`
}

type action struct {
	Tag     string `json:"tag"`
	Actions []any  `json:"actions"`
}

type button struct {
	Tag   string            `json:"tag"`
	Text  text              `json:"text"`
	Type  string            `json:"type"`
	Value map[string]string `json:"value,omitempty"`
	URL   string            `json:"url,omitempty"`
}

type note struct {
	Tag      string `json:"tag"`
	Elements []text `json:"elements"`
}
