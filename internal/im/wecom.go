package im

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/kennethfan/jiaoag/internal/domain"
)

const (
	wecomEndpoint = "wss://openws.work.weixin.qq.com"

	wecomCmdSubscribe = "aibot_subscribe"
	wecomCmdPing      = "ping"
	wecomCmdMsg       = "aibot_msg_callback"
	wecomCmdEvent     = "aibot_event_callback"
	wecomCmdSend      = "aibot_send_msg"

	wecomHeartbeat = 30 * time.Second
	wecomReadLimit = 3 * wecomHeartbeat
)

// WeComOptions 是企业微信「智能机器人」的启动参数。
type WeComOptions struct {
	// BotID / Secret 在「智能机器人」配置页拿。
	BotID  string
	Secret string
	// ChatID 是推消息的群 chatid；只接受这个群里的回复。
	ChatID string
	// AllowedUsers 是允许裁决的 userid 列表；空表示该群里谁回复都行。
	AllowedUsers []string
	// UseCard 为 false 时只发 markdown 文本（回复 1/2），不发模板卡片。
	// nil 视为 true：按钮点不动时文本兜底仍然在。
	UseCard *bool
	Logger  *slog.Logger
}

// WeCom 走智能机器人的 aibot 长连接（wss）。
//
// 官方只提供了 Node SDK，这里按协议文档实现最小客户端：subscribe 后收
// msg_callback，主动推送用 send_msg。与钉钉一样是「消息 + 回复 1/2」。
type WeCom struct {
	opts    WeComOptions
	log     *slog.Logger
	pending *Pending
	allowed map[string]bool
	seq     atomic.Int64

	// endpoint 可被测试替换。
	endpoint string

	mu      sync.Mutex
	conn    *websocket.Conn
	writeMu sync.Mutex
	handler Handler
	sent    map[string]time.Time
	closed  bool
}

// NewWeCom 构造企业微信机器人。缺字段直接报错。
func NewWeCom(opts WeComOptions) (*WeCom, error) {
	if strings.TrimSpace(opts.BotID) == "" {
		return nil, fmt.Errorf("im.wecom.bot_id 不能为空")
	}
	if strings.TrimSpace(opts.Secret) == "" {
		return nil, fmt.Errorf("im.wecom.secret 不能为空")
	}
	if strings.TrimSpace(opts.ChatID) == "" {
		return nil, fmt.Errorf("im.wecom.chat_id 不能为空")
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	allowed := make(map[string]bool, len(opts.AllowedUsers))
	for _, id := range opts.AllowedUsers {
		if id = strings.TrimSpace(id); id != "" {
			allowed[id] = true
		}
	}
	return &WeCom{
		opts:     opts,
		log:      log,
		pending:  NewPending(),
		allowed:  allowed,
		endpoint: wecomEndpoint,
		sent:     make(map[string]time.Time),
	}, nil
}

// Name 实现 Channel。
func (w *WeCom) Name() string { return "wecom" }

// Start 建立长连接。断线由本方法自己重连，错误只进日志。
func (w *WeCom) Start(ctx context.Context, handler Handler) {
	w.mu.Lock()
	w.handler = handler
	w.mu.Unlock()
	go w.loop(ctx)
}

// Close 断开连接。可重复调用。
func (w *WeCom) Close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	conn := w.conn
	w.conn = nil
	w.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

// SendApproval 推一条 markdown 消息。
func (w *WeCom) SendApproval(ctx context.Context, c Card) error {
	if c.ApprovalID == "" {
		return fmt.Errorf("im: 审批 id 为空")
	}
	if w.alreadySent(c.ApprovalID) {
		return nil
	}
	item := Item{ApprovalID: c.ApprovalID, SessionID: c.SessionID}
	if w.useCard() {
		if err := w.send(ctx, wecomCmdSend, wecomCardBody(w.opts.ChatID, c)); err != nil {
			return err
		}
		// task_id 就是审批 id：按钮回调只带它，靠它反查。
		w.pending.Set(c.ApprovalID, item)
	} else {
		body := map[string]any{
			"chatid":  w.opts.ChatID,
			"msgtype": "markdown",
			"markdown": map[string]string{
				"content": Message(c),
			},
		}
		if err := w.send(ctx, wecomCmdSend, body); err != nil {
			return err
		}
	}
	w.rememberSent(c.ApprovalID)
	// 文本兜底永远可用：卡片按钮未验证，回复 1/2 是唯一确定能走通的路。
	w.pending.Set(w.opts.ChatID, item)
	w.log.Info("已推送企业微信审批消息", "approval", c.ApprovalID, "card", w.useCard(), "kind", string(c.Kind))
	return nil
}

// loop 维持连接：连上 → subscribe → 收帧；断开后按 1s 起、最多 30s 退避重连。
func (w *WeCom) loop(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil || w.isClosed() {
			return
		}
		err := w.run(ctx)
		if ctx.Err() != nil || w.isClosed() {
			return
		}
		w.log.Warn("企业微信长连接断开，稍后重连", "err", err, "after", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}

// run 是一个连接的生命周期。
func (w *WeCom) run(ctx context.Context) error {
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	conn, _, err := dialer.DialContext(ctx, w.endpoint, http.Header{})
	if err != nil {
		return fmt.Errorf("连接企业微信失败: %w", err)
	}
	w.mu.Lock()
	closed := w.closed
	w.mu.Unlock()
	if closed {
		_ = conn.Close()
		return fmt.Errorf("已关闭")
	}
	defer func() {
		w.mu.Lock()
		if w.conn == conn {
			w.conn = nil
		}
		w.mu.Unlock()
		_ = conn.Close()
	}()

	if err := w.sendFrame(ctx, conn, wecomCmdSubscribe, map[string]string{
		"bot_id": w.opts.BotID,
		"secret": w.opts.Secret,
	}); err != nil {
		return fmt.Errorf("订阅企业微信失败: %w", err)
	}
	// 等订阅回执再宣布就绪：凭证不对时服务端会回一个 errcode，连上不等于能用。
	if err := w.awaitSubscribeAck(ctx, conn); err != nil {
		return err
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return fmt.Errorf("已关闭")
	}
	w.conn = conn
	w.mu.Unlock()
	w.log.Info("企业微信长连接已就绪")

	stopPing := make(chan struct{})
	defer close(stopPing)
	go func() {
		ticker := time.NewTicker(wecomHeartbeat)
		defer ticker.Stop()
		for {
			select {
			case <-stopPing:
				return
			case <-ticker.C:
				if err := w.sendFrame(context.Background(), conn, wecomCmdPing, nil); err != nil {
					return
				}
			}
		}
	}()

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_ = conn.SetReadDeadline(time.Now().Add(wecomReadLimit))
		var frame wecomFrame
		if err := conn.ReadJSON(&frame); err != nil {
			return err
		}
		w.handleFrame(ctx, frame)
	}
}

// awaitSubscribeAck 等订阅回执。errcode 非 0 视为失败——凭证错、机器人没开长连接
// 都会走到这里，早点报出来比「连上但永远收不到消息」好查。
//
// 回执之前万一来了一条消息（理论上不会），照常处理，不丢。
func (w *WeCom) awaitSubscribeAck(ctx context.Context, conn *websocket.Conn) error {
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		var frame wecomFrame
		if err := conn.ReadJSON(&frame); err != nil {
			return fmt.Errorf("订阅企业微信失败: %w", err)
		}
		if frame.Cmd == wecomCmdMsg || frame.Cmd == wecomCmdEvent {
			w.handleFrame(ctx, frame)
			continue
		}
		if frame.Cmd == wecomCmdSubscribe {
			if frame.ErrCode != 0 {
				msg := frame.ErrMsg
				if msg == "" {
					msg = "未知错误"
				}
				return fmt.Errorf("订阅企业微信失败: errcode=%d %s", frame.ErrCode, msg)
			}
			return nil
		}
		if frame.ErrCode != 0 {
			return fmt.Errorf("订阅企业微信失败: errcode=%d %s", frame.ErrCode, frame.ErrMsg)
		}
	}
}

func (w *WeCom) handleFrame(ctx context.Context, frame wecomFrame) {
	if frame.Cmd == wecomCmdEvent {
		w.handleCardEvent(ctx, frame.Body)
		return
	}
	if frame.Cmd != wecomCmdMsg {
		return
	}
	var msg wecomIncoming
	if err := json.Unmarshal(frame.Body, &msg); err != nil {
		return
	}
	if msg.MsgType != "text" {
		return
	}
	chat := strings.TrimSpace(msg.ChatID)
	if chat == "" {
		chat = w.opts.ChatID
	}
	// 只处理配置的群：机器人被拉进别的群时不该跟着响应。
	if chat != w.opts.ChatID {
		return
	}
	if !w.userAllowed(msg.From.UserID) {
		w.log.Warn("企业微信审批：发送者不在允许名单", "user", msg.From.UserID)
		return
	}
	item, decision, ok := ResolveText(w.pending, chat, msg.Text.Content)
	if !ok {
		return
	}
	if err := w.handle(ctx, item, decision); err != nil {
		w.log.Warn("企业微信审批失败", "approval", item.ApprovalID, "err", err)
		return
	}
	w.pending.Forget(chat)
}

// useCard 报告是否发模板卡片：没显式关掉就发。
func (w *WeCom) useCard() bool {
	if w.opts.UseCard == nil {
		return true
	}
	return *w.opts.UseCard
}

// wecomCardBody 是按钮交互卡片的请求体。
//
// 企业微信的模板卡片在 aibot 上能否回传点击事件尚未验证，所以卡片之外仍然
// 会记文本待办：点不动时回复 1/2 照样能批。
func wecomCardBody(chatID string, c Card) map[string]any {
	title := "待审批 · " + KindTitle(c.Kind)
	sub := strings.TrimSpace(c.Summary)
	if c.Reason != "" {
		sub = strings.TrimSpace(sub + "\n" + c.Reason)
	}
	card := map[string]any{
		"card_type":      "button_interaction",
		"task_id":        c.ApprovalID,
		"main_title":     map[string]string{"title": title, "desc": sub},
		"sub_title_text": Message(c),
		"horizontal_content_list": []map[string]string{
			{"keyname": "会话", "value": c.SessionID},
			{"keyname": "任务", "value": c.TaskID},
		},
		"button_list": []map[string]any{
			{"text": "批准一次", "style": 1, "key": "approve"},
			{"text": "拒绝", "style": 2, "key": "deny"},
		},
	}
	return map[string]any{
		"chatid":        chatID,
		"msgtype":       "template_card",
		"template_card": card,
	}
}

// handleCardEvent 处理模板卡片的按钮点击。
//
// 事件形状按应用消息那套推的：key 是按钮标识，task_id 是我们发出去的审批 id。
// 如果 aibot 实际不回这类事件，这段永远不会被触发，文本兜底照旧生效。
func (w *WeCom) handleCardEvent(ctx context.Context, body json.RawMessage) {
	var ev struct {
		MsgType  string `json:"msgtype"`
		ChatID   string `json:"chatid"`
		TaskID   string `json:"task_id"`
		EventKey string `json:"key"`
		From     struct {
			UserID string `json:"userid"`
		} `json:"from"`
		Event struct {
			EventType string `json:"eventtype"`
			TaskID    string `json:"task_id"`
			Key       string `json:"key"`
		} `json:"event"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return
	}
	taskID := strings.TrimSpace(ev.TaskID)
	key := strings.TrimSpace(ev.EventKey)
	if taskID == "" {
		taskID = strings.TrimSpace(ev.Event.TaskID)
	}
	if key == "" {
		key = strings.TrimSpace(ev.Event.Key)
	}
	if taskID == "" || key == "" {
		return
	}
	if chat := strings.TrimSpace(ev.ChatID); chat != "" && chat != w.opts.ChatID {
		return
	}
	if !w.userAllowed(ev.From.UserID) {
		w.log.Warn("企业微信卡片：操作者不在允许名单", "user", ev.From.UserID)
		return
	}
	item, ok := w.pending.Get(taskID)
	if !ok {
		w.log.Debug("企业微信卡片事件没有对应的待审批", "task_id", taskID)
		return
	}
	var decision domain.Decision
	switch strings.ToLower(key) {
	case "approve":
		decision = domain.DecisionAllowOnce
	case "deny":
		decision = domain.DecisionDeny
	}
	if decision == "" {
		return
	}
	if err := w.handle(ctx, item, decision); err != nil {
		w.log.Warn("企业微信卡片裁决失败", "approval", item.ApprovalID, "err", err)
		return
	}
	w.pending.Forget(taskID)
}

func (w *WeCom) send(ctx context.Context, cmd string, body any) error {
	w.mu.Lock()
	conn := w.conn
	w.mu.Unlock()
	if conn == nil {
		return fmt.Errorf("企业微信长连接未就绪")
	}
	return w.sendFrame(ctx, conn, cmd, body)
}

func (w *WeCom) sendFrame(ctx context.Context, conn *websocket.Conn, cmd string, body any) error {
	payload := map[string]any{
		"cmd":     cmd,
		"headers": map[string]string{"req_id": fmt.Sprintf("%s_%d", cmd, w.seq.Add(1))},
	}
	if body != nil {
		payload["body"] = body
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	// 写超时要走 SetWriteDeadline；conn 同时被读循环使用，写入必须串行。
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	return conn.WriteMessage(websocket.TextMessage, data)
}

func (w *WeCom) handle(ctx context.Context, item Item, decision domain.Decision) error {
	w.mu.Lock()
	h := w.handler
	w.mu.Unlock()
	if h == nil {
		return fmt.Errorf("im: 尚未开始接收裁决")
	}
	return h(ctx, item, decision)
}

func (w *WeCom) userAllowed(userID string) bool {
	if len(w.allowed) == 0 {
		return true
	}
	return w.allowed[strings.TrimSpace(userID)]
}

func (w *WeCom) isClosed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closed
}

func (w *WeCom) alreadySent(approvalID string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	at, ok := w.sent[approvalID]
	if !ok {
		return false
	}
	if time.Since(at) > dedupeTTL {
		delete(w.sent, approvalID)
		return false
	}
	return true
}

func (w *WeCom) rememberSent(approvalID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	for id, at := range w.sent {
		if now.Sub(at) > dedupeTTL {
			delete(w.sent, id)
		}
	}
	w.sent[approvalID] = now
}

type wecomFrame struct {
	Cmd     string            `json:"cmd,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    json.RawMessage   `json:"body,omitempty"`
	ErrCode int               `json:"errcode,omitempty"`
	ErrMsg  string            `json:"errmsg,omitempty"`
}

type wecomIncoming struct {
	MsgID    string `json:"msgid"`
	ChatID   string `json:"chatid"`
	ChatType string `json:"chattype"`
	MsgType  string `json:"msgtype"`
	From     struct {
		UserID string `json:"userid"`
	} `json:"from"`
	Text struct {
		Content string `json:"content"`
	} `json:"text"`
}
