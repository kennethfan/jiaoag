package im

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/kennethfan/jiaoag/internal/domain"
)

func textCard() Card {
	return Card{
		ApprovalID: "apr_1",
		SessionID:  "ses_1",
		TaskID:     "tsk_1",
		Kind:       domain.ApprovalDiff,
		Summary:    "notes/a.md",
		Reason:     "工作区外写入需要确认",
		DetailURL:  "https://jiaog.example.com/m/a/v1.abc",
	}
}

func TestMessageRendersSummaryAndHint(t *testing.T) {
	msg := Message(textCard())
	for _, want := range []string{
		"【待审批 · 写文件】", "会话：ses_1", "任务：tsk_1",
		"目标：notes/a.md", "为什么问：工作区外写入需要确认",
		"详情：https://jiaog.example.com/m/a/v1.abc",
		"回复 1 批准 / 2 拒绝",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("消息缺少 %q\n%s", want, msg)
		}
	}

	// 没有绝对链接时不该出现「详情」，相对路径对方打不开。
	c := textCard()
	c.DetailURL = ""
	c.DetailPath = "/m/a/v1.abc"
	if strings.Contains(Message(c), "详情：") {
		t.Errorf("没有绝对链接时不该给详情行\n%s", Message(c))
	}
}

func TestDingTalkBodyCarriesMarkdownParam(t *testing.T) {
	body, err := dingtalkBody(DingTalkOptions{
		RobotCode: "ding_robot", ConversationID: "cid_1",
	}, textCard())
	if err != nil {
		t.Fatalf("构造消息体: %v", err)
	}
	var out map[string]string
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("消息体不是 JSON 对象: %v", err)
	}
	if out["robotCode"] != "ding_robot" || out["openConversationId"] != "cid_1" {
		t.Fatalf("机器人或会话不对: %v", out)
	}
	if out["msgKey"] != dingtalkMarkdownKey {
		t.Fatalf("msgKey 应为 %s，得到 %q", dingtalkMarkdownKey, out["msgKey"])
	}
	// msgParam 必须是 JSON 字符串，而不是对象——钉钉接口对这点很挑。
	var param struct {
		Title string `json:"title"`
		Text  string `json:"text"`
	}
	if err := json.Unmarshal([]byte(out["msgParam"]), &param); err != nil {
		t.Fatalf("msgParam 不是可解析的 JSON 字符串: %v (%q)", err, out["msgParam"])
	}
	if param.Title != "待审批 · 写文件" || !strings.Contains(param.Text, "notes/a.md") {
		t.Fatalf("msgParam 内容不对: %+v", param)
	}
}

func TestDingTalkRejectsIncompleteOptions(t *testing.T) {
	base := DingTalkOptions{
		ClientID: "id", ClientSecret: "s", RobotCode: "r", ConversationID: "c",
	}
	if _, err := NewDingTalk(base); err != nil {
		t.Fatalf("完整配置应通过: %v", err)
	}
	missing := []DingTalkOptions{
		{ClientSecret: "s", RobotCode: "r", ConversationID: "c"},
		{ClientID: "id", RobotCode: "r", ConversationID: "c"},
		{ClientID: "id", ClientSecret: "s", ConversationID: "c"},
		{ClientID: "id", ClientSecret: "s", RobotCode: "r"},
	}
	for _, opts := range missing {
		if _, err := NewDingTalk(opts); err == nil {
			t.Errorf("缺字段应报错: %+v", opts)
		}
	}
}

func TestWeComRejectsIncompleteOptions(t *testing.T) {
	if _, err := NewWeCom(WeComOptions{BotID: "b", Secret: "s", ChatID: "c"}); err != nil {
		t.Fatalf("完整配置应通过: %v", err)
	}
	for _, opts := range []WeComOptions{
		{Secret: "s", ChatID: "c"},
		{BotID: "b", ChatID: "c"},
		{BotID: "b", Secret: "s"},
	} {
		if _, err := NewWeCom(opts); err == nil {
			t.Errorf("缺字段应报错: %+v", opts)
		}
	}
}

// fakeWeCom 是一个最小的智能机器人服务端：验证订阅帧，回一条消息，收推送。
type fakeWeCom struct {
	upgrader websocket.Upgrader
	sub      chan map[string]any
	sent     chan map[string]any
}

func newFakeWeCom() *fakeWeCom {
	return &fakeWeCom{
		upgrader: websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
		sub:      make(chan map[string]any, 1),
		sent:     make(chan map[string]any, 1),
	}
}

func (f *fakeWeCom) handler(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	for {
		var frame map[string]any
		if err := conn.ReadJSON(&frame); err != nil {
			return
		}
		switch frame["cmd"] {
		case wecomCmdSubscribe:
			f.sub <- frame
			// 回执：真服务端会回一个同 cmd 的帧，errcode=0 表示订阅成功。
			_ = conn.WriteJSON(map[string]any{
				"cmd":     wecomCmdSubscribe,
				"headers": map[string]string{"req_id": "ack"},
				"errcode": 0,
			})
		case wecomCmdSend:
			f.sent <- frame
			return
		}
	}
}

// sendWhenReady 等订阅回执处理完再推送：真实场景里审批来自事件，总在就绪之后，
// 测试里需要自己等这一小段。
func sendWhenReady(t *testing.T, bot *WeCom, c Card) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		err := bot.SendApproval(context.Background(), c)
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("推送审批: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWeComSubscribesSendsAndResolvesText(t *testing.T) {
	fake := newFakeWeCom()
	var connMu sync.Mutex
	var conn *websocket.Conn
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := fake.upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("升级失败: %v", err)
			return
		}
		connMu.Lock()
		conn = c
		connMu.Unlock()
		fake.handler(t, c)
	}))
	defer srv.Close()

	markdownOnly := false
	bot, err := NewWeCom(WeComOptions{BotID: "bot_1", Secret: "s3cr3t", ChatID: "chat_1", UseCard: &markdownOnly})
	if err != nil {
		t.Fatalf("构造: %v", err)
	}
	bot.endpoint = "ws" + strings.TrimPrefix(srv.URL, "http")
	defer bot.Close()

	results := make(chan struct {
		item     Item
		decision domain.Decision
	}, 1)
	bot.Start(context.Background(), func(_ context.Context, item Item, decision domain.Decision) error {
		results <- struct {
			item     Item
			decision domain.Decision
		}{item, decision}
		return nil
	})

	select {
	case frame := <-fake.sub:
		body, _ := frame["body"].(map[string]any)
		if body["bot_id"] != "bot_1" || body["secret"] != "s3cr3t" {
			t.Fatalf("订阅帧不对: %v", frame)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("没收到订阅帧")
	}

	// 先推一条审批，让 Pending 记住它，再用文本回复裁决。
	sendWhenReady(t, bot, textCard())
	select {
	case frame := <-fake.sent:
		body, _ := frame["body"].(map[string]any)
		if frame["cmd"] != wecomCmdSend || body["chatid"] != "chat_1" || body["msgtype"] != "markdown" {
			t.Fatalf("推送帧不对: %v", frame)
		}
		md, _ := body["markdown"].(map[string]any)
		if !strings.Contains(md["content"].(string), "notes/a.md") {
			t.Fatalf("推送内容不对: %v", md)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("没收到推送帧")
	}

	connMu.Lock()
	c := conn
	connMu.Unlock()
	if c == nil {
		t.Fatal("服务端没拿到连接")
	}
	incoming := map[string]any{
		"cmd":     wecomCmdMsg,
		"headers": map[string]string{"req_id": "x"},
		"body": map[string]any{
			"msgid": "m1", "chatid": "chat_1", "msgtype": "text",
			"from": map[string]string{"userid": "u1"},
			"text": map[string]string{"content": "1"},
		},
	}
	if err := c.WriteJSON(incoming); err != nil {
		t.Fatalf("发送消息帧: %v", err)
	}

	select {
	case got := <-results:
		if got.item.ApprovalID != "apr_1" || got.decision != domain.DecisionAllowOnce {
			t.Fatalf("裁决不对: %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("文本 1 没有触发裁决")
	}
}

func TestWeComIgnoresOtherChatsAndUsers(t *testing.T) {
	fake := newFakeWeCom()
	var connMu sync.Mutex
	var conn *websocket.Conn
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := fake.upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		connMu.Lock()
		conn = c
		connMu.Unlock()
		fake.handler(t, c)
	}))
	defer srv.Close()

	bot, err := NewWeCom(WeComOptions{
		BotID: "bot_1", Secret: "s", ChatID: "chat_1", AllowedUsers: []string{"u_ok"},
	})
	if err != nil {
		t.Fatalf("构造: %v", err)
	}
	bot.endpoint = "ws" + strings.TrimPrefix(srv.URL, "http")
	defer bot.Close()

	called := make(chan struct{}, 1)
	bot.Start(context.Background(), func(context.Context, Item, domain.Decision) error {
		called <- struct{}{}
		return nil
	})
	select {
	case <-fake.sub:
	case <-time.After(5 * time.Second):
		t.Fatal("没收到订阅帧")
	}
	sendWhenReady(t, bot, textCard())
	<-fake.sent

	connMu.Lock()
	c := conn
	connMu.Unlock()

	send := func(chat, user string) {
		_ = c.WriteJSON(map[string]any{
			"cmd":     wecomCmdMsg,
			"headers": map[string]string{"req_id": "x"},
			"body": map[string]any{
				"msgid": "m", "chatid": chat, "msgtype": "text",
				"from": map[string]string{"userid": user},
				"text": map[string]string{"content": "1"},
			},
		})
	}
	send("chat_other", "u_ok") // 别的群：忽略
	send("chat_1", "u_other")  // 名单外：忽略
	select {
	case <-called:
		t.Fatal("别的群/名单外的人不该触发裁决")
	case <-time.After(300 * time.Millisecond):
	}
	send("chat_1", "u_ok")
	select {
	case <-called:
	case <-time.After(5 * time.Second):
		t.Fatal("名单内的人回复 1 应触发裁决")
	}
}
