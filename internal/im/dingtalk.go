package im

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/card"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/client"

	"github.com/kennethfan/jiaoag/internal/domain"
)

const (
	dingtalkDefaultEndpoint = "https://api.dingtalk.com"
	// dingtalkMarkdownKey 是机器人消息的模板名；sampleMarkdown 是官方内置模板，
	// 不需要在卡片平台建任何东西。这也是选「消息 + 回复 1/2」而不是互动卡片的原因：
	// 互动卡片必须先建模板才能投递。
	dingtalkMarkdownKey = "sampleMarkdown"
)

// DingTalkOptions 是钉钉机器人的启动参数。
type DingTalkOptions struct {
	ClientID     string
	ClientSecret string
	// RobotCode 是机器人应用的 robotCode（开发者后台「机器人」页）。
	RobotCode string
	// ConversationID 是推消息的群 openConversationId（不是 chatId）。
	ConversationID string
	// CardTemplateID 是互动卡片模板 id：配了就用卡片按钮，留空退回 markdown
	// + 回复 1/2。模板里的两个按钮 actionId 必须是 approve / deny（见文档）。
	CardTemplateID string
	// AllowedStaffIDs 是允许裁决的 staffId 列表；空表示该群里谁回复都行。
	AllowedStaffIDs []string
	Logger          *slog.Logger
}

// DingTalk 走 Stream 模式：回调从长连接回来，发送走 OpenAPI。
//
// 与飞书的差别：没有交互卡片，人靠「回复 1 / 2」完成裁决。好处是不用去
// 卡片平台建模板，配好凭证就能用。
type DingTalk struct {
	opts    DingTalkOptions
	log     *slog.Logger
	pending *Pending
	allowed map[string]bool

	stream *client.StreamClient
	http   *http.Client
	api    string

	mu       sync.Mutex
	handler  Handler
	token    string
	tokenExp time.Time
	sent     map[string]time.Time
	closed   bool
}

// NewDingTalk 构造钉钉机器人。缺字段直接报错：半配置只会安静地不推送。
func NewDingTalk(opts DingTalkOptions) (*DingTalk, error) {
	if strings.TrimSpace(opts.ClientID) == "" {
		return nil, fmt.Errorf("im.dingtalk.client_id 不能为空")
	}
	if strings.TrimSpace(opts.ClientSecret) == "" {
		return nil, fmt.Errorf("im.dingtalk.client_secret 不能为空")
	}
	if strings.TrimSpace(opts.RobotCode) == "" {
		return nil, fmt.Errorf("im.dingtalk.robot_code 不能为空")
	}
	if strings.TrimSpace(opts.ConversationID) == "" {
		return nil, fmt.Errorf("im.dingtalk.conversation_id 不能为空")
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	allowed := make(map[string]bool, len(opts.AllowedStaffIDs))
	for _, id := range opts.AllowedStaffIDs {
		if id = strings.TrimSpace(id); id != "" {
			allowed[id] = true
		}
	}
	return &DingTalk{
		opts:    opts,
		log:     log,
		pending: NewPending(),
		allowed: allowed,
		http:    &http.Client{Timeout: sendTimeout},
		api:     dingtalkDefaultEndpoint,
		sent:    make(map[string]time.Time),
	}, nil
}

// Name 实现 Channel。
func (d *DingTalk) Name() string { return "dingtalk" }

// Start 建立 Stream 连接并注册机器人消息回调。
//
// SDK 自己重连；这里只把错误记进日志——IM 是旁路能力，连不上不该让服务端
// 起不来（与飞书一致）。
func (d *DingTalk) Start(ctx context.Context, handler Handler) {
	d.mu.Lock()
	d.handler = handler
	if d.stream == nil {
		d.stream = client.NewStreamClient(
			client.WithAppCredential(client.NewAppCredentialConfig(d.opts.ClientID, d.opts.ClientSecret)),
			client.WithAutoReconnect(true),
		)
		d.stream.RegisterChatBotCallbackRouter(d.onChatbotMessage)
		// 卡片回调与文本回调可以同时注册：没配模板时前者永远收不到消息。
		d.stream.RegisterCardCallbackRouter(d.onCardCallback)
	}
	stream := d.stream
	d.mu.Unlock()

	go func() {
		if err := stream.Start(ctx); err != nil && ctx.Err() == nil {
			d.log.Warn("钉钉 Stream 连接已断开", "err", err)
		}
	}()
}

// Close 断开 Stream 连接。可重复调用。
func (d *DingTalk) Close() {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.closed = true
	stream := d.stream
	d.mu.Unlock()
	if stream != nil {
		stream.Close()
	}
}

// SendApproval 把审批推成一条 markdown 群消息。
func (d *DingTalk) SendApproval(ctx context.Context, c Card) error {
	if c.ApprovalID == "" {
		return fmt.Errorf("im: 审批 id 为空")
	}
	if d.alreadySent(c.ApprovalID) {
		return nil
	}
	token, err := d.accessToken(ctx)
	if err != nil {
		return err
	}
	if d.opts.CardTemplateID != "" {
		if err := d.deliverCard(ctx, token, c); err != nil {
			return err
		}
		d.rememberSent(c.ApprovalID)
		d.log.Info("已推送钉钉审批卡片", "approval", c.ApprovalID, "kind", string(c.Kind))
		return nil
	}
	body, err := dingtalkBody(d.opts, c)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		d.api+"/v1.0/robot/groupMessages/send", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-acs-dingtalk-access-token", token)
	resp, err := d.http.Do(req)
	if err != nil {
		return fmt.Errorf("发送钉钉审批消息失败: %w", err)
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("发送钉钉审批消息失败: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(payload)))
	}
	d.rememberSent(c.ApprovalID)
	d.pending.Set(d.opts.ConversationID, Item{ApprovalID: c.ApprovalID, SessionID: c.SessionID})
	d.log.Info("已推送钉钉审批消息", "approval", c.ApprovalID, "kind", string(c.Kind))
	return nil
}

// deliverCard 用互动卡片投递一条审批。
//
// outTrackId 用审批 id：卡片回调只带 outTrackId，靠它反查「批的是哪一条」，
// 这样模板本身不需要绑定任何审批字段——模板里只要有 approve / deny 两个按钮。
func (d *DingTalk) deliverCard(ctx context.Context, token string, c Card) error {
	body, err := json.Marshal(map[string]any{
		"cardTemplateId": d.opts.CardTemplateID,
		"outTrackId":     c.ApprovalID,
		"callbackType":   "STREAM",
		"openSpaceId":    "dtv1.card//IM_GROUP." + d.opts.ConversationID,
		"userIdType":     1,
		"cardData": map[string]any{
			"cardParamMap": map[string]string{
				"title":      "待审批 · " + KindTitle(c.Kind),
				"summary":    c.Summary,
				"session_id": c.SessionID,
				"task_id":    c.TaskID,
				"reason":     c.Reason,
			},
		},
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		d.api+"/v1.0/card/instances/createAndDeliver", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-acs-dingtalk-access-token", token)
	resp, err := d.http.Do(req)
	if err != nil {
		return fmt.Errorf("发送钉钉审批卡片失败: %w", err)
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("发送钉钉审批卡片失败: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(payload)))
	}
	// 卡片回调按 outTrackId 反查，与文本兜底按会话记录互不干扰。
	d.pending.Set(c.ApprovalID, Item{ApprovalID: c.ApprovalID, SessionID: c.SessionID})
	return nil
}

// onCardCallback 处理互动卡片的按钮点击。
//
// 决策来自 actionId：模板里两个按钮必须分别叫 approve / deny。用动作名而不是
// 下标，是因为下标取决于模板里按钮的顺序，换模板就会错位。
func (d *DingTalk) onCardCallback(ctx context.Context, req *card.CardRequest) (*card.CardResponse, error) {
	if req == nil {
		return &card.CardResponse{}, nil
	}
	if !d.staffAllowed(req.UserId) {
		d.log.Warn("钉钉审批卡片：操作者不在允许名单", "staff", req.UserId)
		return &card.CardResponse{}, nil
	}
	item, ok := d.pending.Get(req.OutTrackId)
	if !ok {
		d.log.Debug("钉钉卡片回调没有对应的待审批", "out_track_id", req.OutTrackId)
		return &card.CardResponse{}, nil
	}
	var decision domain.Decision
	for _, action := range req.CardActionData.CardPrivateData.ActionIdList {
		switch strings.ToLower(strings.TrimSpace(action)) {
		case "approve":
			decision = domain.DecisionAllowOnce
		case "deny":
			decision = domain.DecisionDeny
		}
	}
	if decision == "" {
		d.log.Debug("钉钉卡片回调没有可识别的动作", "actions", req.CardActionData.CardPrivateData.ActionIdList)
		return &card.CardResponse{}, nil
	}
	if err := d.handle(ctx, item, decision); err != nil {
		d.log.Warn("钉钉卡片裁决失败", "approval", item.ApprovalID, "err", err)
		return &card.CardResponse{}, nil
	}
	d.pending.Forget(req.OutTrackId)
	return &card.CardResponse{}, nil
}

// onChatbotMessage 处理群里发给机器人的消息，只认 1 / 2。
func (d *DingTalk) onChatbotMessage(ctx context.Context, data *chatbot.BotCallbackDataModel) ([]byte, error) {
	if data == nil || data.Msgtype != "text" {
		return []byte(""), nil
	}
	if !d.staffAllowed(data.SenderStaffId) {
		d.log.Warn("钉钉审批：发送者不在允许名单", "staff", data.SenderStaffId)
		return []byte(""), nil
	}
	conversation := strings.TrimSpace(data.ConversationId)
	if conversation == "" {
		conversation = d.opts.ConversationID
	}
	item, decision, ok := ResolveText(d.pending, conversation, data.Text.Content)
	if !ok {
		return []byte(""), nil
	}
	if err := d.handle(ctx, item, decision); err != nil {
		d.log.Warn("钉钉审批失败", "approval", item.ApprovalID, "err", err)
		return []byte(""), nil
	}
	d.pending.Forget(conversation)
	return []byte(""), nil
}

func (d *DingTalk) handle(ctx context.Context, item Item, decision domain.Decision) error {
	d.mu.Lock()
	h := d.handler
	d.mu.Unlock()
	if h == nil {
		return fmt.Errorf("im: 尚未开始接收裁决")
	}
	return h(ctx, item, decision)
}

func (d *DingTalk) staffAllowed(staffID string) bool {
	if len(d.allowed) == 0 {
		return true
	}
	return d.allowed[strings.TrimSpace(staffID)]
}

// accessToken 取（并缓存）应用 access token。钉钉返回的过期时间留 5 分钟余量。
func (d *DingTalk) accessToken(ctx context.Context) (string, error) {
	d.mu.Lock()
	if d.token != "" && time.Now().Before(d.tokenExp) {
		token := d.token
		d.mu.Unlock()
		return token, nil
	}
	d.mu.Unlock()

	body, _ := json.Marshal(map[string]string{
		"appKey":    d.opts.ClientID,
		"appSecret": d.opts.ClientSecret,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		d.api+"/v1.0/oauth2/accessToken", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("获取钉钉 access token 失败: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("获取钉钉 access token 失败: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		AccessToken string `json:"accessToken"`
		ExpireIn    int64  `json:"expireIn"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.AccessToken == "" {
		return "", fmt.Errorf("获取钉钉 access token 失败: 响应不可解析: %s", strings.TrimSpace(string(raw)))
	}
	ttl := time.Duration(out.ExpireIn) * time.Second
	if ttl <= 0 {
		ttl = time.Hour
	}
	if ttl > 5*time.Minute {
		ttl -= 5 * time.Minute
	}
	d.mu.Lock()
	d.token = out.AccessToken
	d.tokenExp = time.Now().Add(ttl)
	d.mu.Unlock()
	return out.AccessToken, nil
}

// dingtalkBody 是群消息请求体。msgParam 必须是「JSON 字符串」而不是对象，
// 这是钉钉接口一个容易踩的地方。
func dingtalkBody(opts DingTalkOptions, c Card) ([]byte, error) {
	param, err := json.Marshal(map[string]string{
		"title": "待审批 · " + KindTitle(c.Kind),
		"text":  Message(c),
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{
		"robotCode":          opts.RobotCode,
		"openConversationId": opts.ConversationID,
		"msgKey":             dingtalkMarkdownKey,
		"msgParam":           string(param),
	})
}

func (d *DingTalk) alreadySent(approvalID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	at, ok := d.sent[approvalID]
	if !ok {
		return false
	}
	if time.Since(at) > dedupeTTL {
		delete(d.sent, approvalID)
		return false
	}
	return true
}

func (d *DingTalk) rememberSent(approvalID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	for id, at := range d.sent {
		if now.Sub(at) > dedupeTTL {
			delete(d.sent, id)
		}
	}
	d.sent[approvalID] = now
}
