package im

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkdispatch "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"

	"github.com/kennethfan/jiaoag/internal/domain"
)

// sendTimeout 是一次卡片投递的上限：飞书接口偶尔慢，但不该拖住事件回调。
const sendTimeout = 10 * time.Second

// dedupeTTL 是「同一条审批只推一次」的记忆时长。多运行时各自观察事件，
// 同一条审批会被看到多次；重复推卡比漏推更烦人。
const dedupeTTL = 5 * time.Minute

// FeishuOptions 是飞书机器人的启动参数。
type FeishuOptions struct {
	AppID     string
	AppSecret string
	// ChatID 是审批卡片推往的群（oc_ 开头）；只接受这个群里的人回复。
	ChatID string
	// AllowedUsers 是允许点按钮的 open_id 列表；空表示该群里谁点都行。
	AllowedUsers []string
	// Domain 为 Lark 国际版基地址，留空用飞书国内版。
	Domain string
	Logger *slog.Logger
}

// Feishu 是飞书审批机器人。
//
// 它只做两件事：推审批卡片；把按钮点击或文本回复变成一次 handler 调用。
// 裁决本身由调用方交给 app.ResolveApproval——与 TUI、网页走同一条路径。
type Feishu struct {
	opts    FeishuOptions
	log     *slog.Logger
	api     *lark.Client
	client  *larkws.Client
	pending *Pending
	allowed map[string]bool

	mu      sync.Mutex
	handler Handler
	sent    map[string]time.Time
	closed  bool
}

// NewFeishu 构造机器人。缺少 app_id / app_secret / chat_id 直接报错：
// 半配置的机器人只会安静地不发消息，那比启动失败更难查。
func NewFeishu(opts FeishuOptions) (*Feishu, error) {
	if strings.TrimSpace(opts.AppID) == "" {
		return nil, fmt.Errorf("im.feishu.app_id 不能为空")
	}
	if strings.TrimSpace(opts.AppSecret) == "" {
		return nil, fmt.Errorf("im.feishu.app_secret 不能为空")
	}
	if strings.TrimSpace(opts.ChatID) == "" {
		return nil, fmt.Errorf("im.feishu.chat_id 不能为空")
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	clientOpts := []lark.ClientOptionFunc{lark.WithLogLevel(larkcore.LogLevelInfo)}
	if strings.TrimSpace(opts.Domain) != "" {
		clientOpts = append(clientOpts, lark.WithOpenBaseUrl(strings.TrimRight(opts.Domain, "/")))
	}
	allowed := make(map[string]bool, len(opts.AllowedUsers))
	for _, id := range opts.AllowedUsers {
		if id = strings.TrimSpace(id); id != "" {
			allowed[id] = true
		}
	}
	return &Feishu{
		opts:    opts,
		log:     log,
		api:     lark.NewClient(opts.AppID, opts.AppSecret, clientOpts...),
		pending: NewPending(),
		allowed: allowed,
		sent:    make(map[string]time.Time),
	}, nil
}

// Name 实现 Channel。
func (f *Feishu) Name() string { return "feishu" }

// Start 建立长连接并开始接收按钮点击与群消息。
//
// 长连接由 SDK 自动重连；这里只在协程里跑 Start，把它返回的错误记进日志——
// IM 是旁路能力，连不上不该让服务端起不来（与 webhook 一致）。
func (f *Feishu) Start(ctx context.Context, handler Handler) {
	f.mu.Lock()
	f.handler = handler
	f.mu.Unlock()

	dispatcher := larkdispatch.NewEventDispatcher("", "").
		OnP2CardActionTrigger(f.onCardAction).
		OnP2MessageReceiveV1(f.onMessage)
	f.client = larkws.NewClient(f.opts.AppID, f.opts.AppSecret,
		larkws.WithEventHandler(dispatcher),
		larkws.WithLogLevel(larkcore.LogLevelInfo),
		larkws.WithOnReady(func() { f.log.Info("飞书长连接已就绪") }),
		larkws.WithOnError(func(err error) { f.log.Warn("飞书长连接出错", "err", err) }),
	)
	go func() {
		if err := f.client.Start(ctx); err != nil && ctx.Err() == nil {
			f.log.Warn("飞书长连接已断开", "err", err)
		}
	}()
}

// Close 断开长连接。可重复调用。
func (f *Feishu) Close() {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return
	}
	f.closed = true
	client := f.client
	f.mu.Unlock()
	if client != nil {
		client.Close()
	}
}

// SendApproval 推一条审批卡片。同一条审批只推一次。
func (f *Feishu) SendApproval(ctx context.Context, c Card) error {
	if c.ApprovalID == "" {
		return fmt.Errorf("im: 审批 id 为空")
	}
	if f.alreadySent(c.ApprovalID) {
		f.log.Debug("审批卡片已推过，跳过", "approval", c.ApprovalID)
		return nil
	}
	content, err := Content(c)
	if err != nil {
		return err
	}
	req := larkim.NewCreateMessageReqBuilder().
		ReceiveIdType("chat_id").
		Body(&larkim.CreateMessageReqBody{
			ReceiveId: larkcore.StringPtr(f.opts.ChatID),
			MsgType:   larkcore.StringPtr("interactive"),
			Content:   larkcore.StringPtr(content),
		}).
		Build()

	callCtx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	if _, err := f.api.Im.V1.Message.Create(callCtx, req); err != nil {
		return fmt.Errorf("发送审批卡片失败: %w", err)
	}
	f.rememberSent(c.ApprovalID)
	f.pending.Set(f.opts.ChatID, Item{ApprovalID: c.ApprovalID, SessionID: c.SessionID})
	f.log.Info("已推送飞书审批卡片", "approval", c.ApprovalID, "kind", string(c.Kind))
	return nil
}

// onCardAction 处理按钮点击。
func (f *Feishu) onCardAction(ctx context.Context, ev *larkcallback.CardActionTriggerEvent) (*larkcallback.CardActionTriggerResponse, error) {
	if ev == nil || ev.Event == nil || ev.Event.Action == nil {
		return nil, nil
	}
	if !f.userAllowed(openIDOfCallback(ev)) {
		f.log.Warn("飞书审批：操作者不在允许名单", "open_id", openIDOfCallback(ev))
		return toast("warn", "无权审批：这个账号不在 allowed_users 里"), nil
	}
	item, decision, err := ParseValue(ev.Event.Action.Value)
	if err != nil {
		return toast("error", err.Error()), nil
	}
	if err := f.handle(ctx, item, decision); err != nil {
		f.log.Warn("飞书审批失败", "approval", item.ApprovalID, "err", err)
		return toast("error", "裁决失败："+err.Error()), nil
	}
	if chat := openChatOfCallback(ev); chat != "" {
		f.pending.Forget(chat)
	}
	return toast("success", decisionToast(decision)), nil
}

// onMessage 处理文本兜底：回复 1 批准、2 拒绝。
func (f *Feishu) onMessage(ctx context.Context, ev *larkim.P2MessageReceiveV1) error {
	if ev == nil || ev.Event == nil || ev.Event.Message == nil || ev.Event.Sender == nil {
		return nil
	}
	if !f.userAllowed(openIDOfMessage(ev)) {
		return nil
	}
	chat := deref(ev.Event.Message.ChatId)
	if chat == "" || chat != f.opts.ChatID {
		// 只处理配置的那个群：机器人被拉进别的群时不该跟着响应。
		return nil
	}
	if deref(ev.Event.Message.MessageType) != "text" {
		return nil
	}
	var body struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(deref(ev.Event.Message.Content)), &body); err != nil {
		return nil
	}
	decision, ok := ParseText(body.Text)
	if !ok {
		return nil
	}
	item, ok := f.pending.Get(chat)
	if !ok {
		f.log.Debug("文本裁决没有对应的待审批，忽略", "chat", chat)
		return nil
	}
	if err := f.handle(ctx, item, decision); err != nil {
		f.log.Warn("飞书文本裁决失败", "approval", item.ApprovalID, "err", err)
		return nil
	}
	f.pending.Forget(chat)
	return nil
}

// handle 调用外部注入的裁决函数。
func (f *Feishu) handle(ctx context.Context, item Item, decision domain.Decision) error {
	f.mu.Lock()
	h := f.handler
	f.mu.Unlock()
	if h == nil {
		return fmt.Errorf("im: 尚未开始接收裁决")
	}
	return h(ctx, item, decision)
}

func (f *Feishu) userAllowed(openID string) bool {
	if len(f.allowed) == 0 {
		return true
	}
	return f.allowed[openID]
}

func (f *Feishu) alreadySent(approvalID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	at, ok := f.sent[approvalID]
	if !ok {
		return false
	}
	if time.Since(at) > dedupeTTL {
		delete(f.sent, approvalID)
		return false
	}
	return true
}

func (f *Feishu) rememberSent(approvalID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	for id, at := range f.sent {
		if now.Sub(at) > dedupeTTL {
			delete(f.sent, id)
		}
	}
	f.sent[approvalID] = now
}

func toast(kind, content string) *larkcallback.CardActionTriggerResponse {
	return &larkcallback.CardActionTriggerResponse{
		Toast: &larkcallback.Toast{Type: kind, Content: content},
	}
}

func decisionToast(d domain.Decision) string {
	if d == domain.DecisionDeny {
		return "已拒绝"
	}
	return "已批准（一次）"
}

func openIDOfCallback(ev *larkcallback.CardActionTriggerEvent) string {
	if ev == nil || ev.Event == nil || ev.Event.Operator == nil {
		return ""
	}
	return ev.Event.Operator.OpenID
}

func openChatOfCallback(ev *larkcallback.CardActionTriggerEvent) string {
	if ev == nil || ev.Event == nil || ev.Event.Context == nil {
		return ""
	}
	return ev.Event.Context.OpenChatID
}

func openIDOfMessage(ev *larkim.P2MessageReceiveV1) string {
	if ev == nil || ev.Event == nil || ev.Event.Sender == nil || ev.Event.Sender.SenderId == nil {
		return ""
	}
	return deref(ev.Event.Sender.SenderId.OpenId)
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
