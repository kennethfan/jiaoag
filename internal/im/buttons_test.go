package im

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/card"

	"github.com/kennethfan/jiaoag/internal/domain"
)

func dingtalkBot(t *testing.T, opts DingTalkOptions) *DingTalk {
	t.Helper()
	bot, err := NewDingTalk(opts)
	if err != nil {
		t.Fatalf("构造钉钉机器人: %v", err)
	}
	return bot
}

func cardItem() Card {
	return Card{
		ApprovalID: "apr_1",
		SessionID:  "ses_1",
		TaskID:     "tsk_1",
		Kind:       domain.ApprovalDiff,
		Summary:    "notes/a.md",
		Reason:     "工作区外写入需要确认",
	}
}

// 配了模板就不能再退化成 markdown：用户点不到按钮等于功能不存在。
func TestDingTalkDeliversCardWhenTemplateConfigured(t *testing.T) {
	var gotPath, gotToken string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotToken = r.Header.Get("x-acs-dingtalk-access-token")
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer srv.Close()

	bot := dingtalkBot(t, DingTalkOptions{
		ClientID: "id", ClientSecret: "s", RobotCode: "robot",
		ConversationID: "cid_1", CardTemplateID: "tpl_1",
	})
	bot.api = srv.URL
	bot.token = "tok"
	bot.tokenExp = time.Now().Add(time.Hour)

	if err := bot.SendApproval(context.Background(), cardItem()); err != nil {
		t.Fatalf("SendApproval: %v", err)
	}
	if gotPath != "/v1.0/card/instances/createAndDeliver" {
		t.Fatalf("请求路径不对: %s", gotPath)
	}
	if gotToken != "tok" {
		t.Fatalf("缺少访问令牌: %q", gotToken)
	}
	if body["cardTemplateId"] != "tpl_1" || body["outTrackId"] != "apr_1" {
		t.Fatalf("模板或实例 id 不对: %v", body)
	}
	if body["openSpaceId"] != "dtv1.card//IM_GROUP.cid_1" || body["callbackType"] != "STREAM" {
		t.Fatalf("投递位置/回调方式不对: %v", body)
	}
	data, _ := body["cardData"].(map[string]any)
	params, _ := data["cardParamMap"].(map[string]any)
	if params["summary"] != "notes/a.md" || params["session_id"] != "ses_1" {
		t.Fatalf("卡片参数不对: %v", params)
	}
	// 回调要靠 outTrackId 反查，推送时必须记下来。
	if item, ok := bot.pending.Get("apr_1"); !ok || item.ApprovalID != "apr_1" {
		t.Fatalf("pending 没记下 outTrackId: %+v %v", item, ok)
	}
}

func TestDingTalkCardCallbackMapsActions(t *testing.T) {
	cases := []struct {
		action string
		want   domain.Decision
	}{
		{"approve", domain.DecisionAllowOnce},
		{"deny", domain.DecisionDeny},
	}
	for _, tc := range cases {
		t.Run(tc.action, func(t *testing.T) {
			bot := dingtalkBot(t, DingTalkOptions{
				ClientID: "id", ClientSecret: "s", RobotCode: "r", ConversationID: "cid_1",
			})
			bot.pending.Set("apr_1", Item{ApprovalID: "apr_1", SessionID: "ses_1"})

			got := make(chan domain.Decision, 1)
			bot.handler = func(_ context.Context, item Item, d domain.Decision) error {
				if item.ApprovalID != "apr_1" || item.SessionID != "ses_1" {
					t.Errorf("裁决目标不对: %+v", item)
				}
				got <- d
				return nil
			}

			req := &card.CardRequest{
				OutTrackId: "apr_1",
				UserId:     "staff_1",
				CardActionData: card.PrivateCardActionData{
					CardPrivateData: card.CardPrivateData{ActionIdList: []string{tc.action}},
				},
			}
			if _, err := bot.onCardCallback(context.Background(), req); err != nil {
				t.Fatalf("回调处理失败: %v", err)
			}
			select {
			case d := <-got:
				if d != tc.want {
					t.Fatalf("裁决应为 %s，得到 %s", tc.want, d)
				}
			case <-time.After(time.Second):
				t.Fatal("没有触发裁决")
			}
			if _, ok := bot.pending.Get("apr_1"); ok {
				t.Fatal("裁决之后应忘掉这条待办")
			}
		})
	}
}

func TestDingTalkCardCallbackRejectsUnknownAndOutsiders(t *testing.T) {
	bot := dingtalkBot(t, DingTalkOptions{
		ClientID: "id", ClientSecret: "s", RobotCode: "r", ConversationID: "cid_1",
		AllowedStaffIDs: []string{"staff_ok"},
	})
	bot.pending.Set("apr_1", Item{ApprovalID: "apr_1", SessionID: "ses_1"})
	called := false
	bot.handler = func(context.Context, Item, domain.Decision) error { called = true; return nil }

	// 名单外
	if _, err := bot.onCardCallback(context.Background(), &card.CardRequest{
		OutTrackId: "apr_1", UserId: "staff_bad",
		CardActionData: card.PrivateCardActionData{CardPrivateData: card.CardPrivateData{ActionIdList: []string{"approve"}}},
	}); err != nil {
		t.Fatalf("名单外应静默忽略: %v", err)
	}
	// 未知实例
	if _, err := bot.onCardCallback(context.Background(), &card.CardRequest{
		OutTrackId: "apr_none", UserId: "staff_ok",
		CardActionData: card.PrivateCardActionData{CardPrivateData: card.CardPrivateData{ActionIdList: []string{"approve"}}},
	}); err != nil {
		t.Fatalf("未知实例应静默忽略: %v", err)
	}
	if called {
		t.Fatal("这两种情况都不该触发裁决")
	}
}

func TestWeComCardBodyCarriesButtons(t *testing.T) {
	body := wecomCardBody("chat_1", cardItem())
	if body["chatid"] != "chat_1" || body["msgtype"] != "template_card" {
		t.Fatalf("外层字段不对: %v", body)
	}
	tc, _ := body["template_card"].(map[string]any)
	if tc["card_type"] != "button_interaction" || tc["task_id"] != "apr_1" {
		t.Fatalf("卡片类型/任务 id 不对: %v", tc)
	}
	buttons, _ := tc["button_list"].([]map[string]any)
	if len(buttons) != 2 || buttons[0]["key"] != "approve" || buttons[1]["key"] != "deny" {
		t.Fatalf("按钮不对: %v", buttons)
	}
	if tc["sub_title_text"] == "" {
		t.Fatal("缺少摘要文本")
	}
}

func TestWeComCardEventResolves(t *testing.T) {
	bot, err := NewWeCom(WeComOptions{BotID: "b", Secret: "s", ChatID: "chat_1"})
	if err != nil {
		t.Fatalf("构造: %v", err)
	}
	bot.pending.Set("apr_1", Item{ApprovalID: "apr_1", SessionID: "ses_1"})
	got := make(chan domain.Decision, 1)
	bot.handler = func(_ context.Context, _ Item, d domain.Decision) error { got <- d; return nil }
	bot.conn = nil // 事件处理不依赖连接

	// 形状一：平铺
	flat := `{"msgtype":"event","chatid":"chat_1","task_id":"apr_1","key":"approve","from":{"userid":"u1"}}`
	bot.handleCardEvent(context.Background(), json.RawMessage(flat))
	select {
	case d := <-got:
		if d != domain.DecisionAllowOnce {
			t.Fatalf("应为批准，得到 %s", d)
		}
	case <-time.After(time.Second):
		t.Fatal("平铺事件没有触发裁决")
	}

	// 形状二：嵌套 event
	bot.pending.Set("apr_2", Item{ApprovalID: "apr_2", SessionID: "ses_2"})
	nested := `{"msgtype":"event","chatid":"chat_1","event":{"eventtype":"template_card_event","task_id":"apr_2","key":"deny"}}`
	bot.handleCardEvent(context.Background(), json.RawMessage(nested))
	select {
	case d := <-got:
		if d != domain.DecisionDeny {
			t.Fatalf("应为拒绝，得到 %s", d)
		}
	case <-time.After(time.Second):
		t.Fatal("嵌套事件没有触发裁决")
	}
}

func TestWeComCardEventIgnoresOtherChats(t *testing.T) {
	bot, err := NewWeCom(WeComOptions{BotID: "b", Secret: "s", ChatID: "chat_1"})
	if err != nil {
		t.Fatalf("构造: %v", err)
	}
	bot.pending.Set("apr_1", Item{ApprovalID: "apr_1", SessionID: "ses_1"})
	called := false
	bot.handler = func(context.Context, Item, domain.Decision) error { called = true; return nil }

	bot.handleCardEvent(context.Background(),
		json.RawMessage(`{"msgtype":"event","chatid":"chat_other","task_id":"apr_1","key":"approve"}`))
	if called {
		t.Fatal("别的群的事件不该触发裁决")
	}
}

func TestWeComUseCardFalseFallsBackToMarkdown(t *testing.T) {
	off := false
	bot, err := NewWeCom(WeComOptions{BotID: "b", Secret: "s", ChatID: "chat_1", UseCard: &off})
	if err != nil {
		t.Fatalf("构造: %v", err)
	}
	if bot.useCard() {
		t.Fatal("use_card=false 时不该发卡片")
	}
	on := true
	bot2, err := NewWeCom(WeComOptions{BotID: "b", Secret: "s", ChatID: "chat_1", UseCard: &on})
	if err != nil {
		t.Fatalf("构造: %v", err)
	}
	if !bot2.useCard() {
		t.Fatal("use_card=true 时应发卡片")
	}
	// 默认（未配）发卡片；按钮点不动还有回复 1/2。
	def, err := NewWeCom(WeComOptions{BotID: "b", Secret: "s", ChatID: "chat_1"})
	if err != nil {
		t.Fatalf("构造: %v", err)
	}
	if !def.useCard() {
		t.Fatal("未配置时应默认发卡片")
	}
}

// 防止 JSON 结构漂移时静默失效：卡片正文里必须能看出是哪条审批。
func TestWeComCardBodyMentionsApproval(t *testing.T) {
	body := wecomCardBody("chat_1", cardItem())
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("序列化: %v", err)
	}
	if !strings.Contains(string(raw), "notes/a.md") {
		t.Fatalf("卡片缺少摘要: %s", raw)
	}
}
