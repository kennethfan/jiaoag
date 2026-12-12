package im

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
)

func sampleCard() Card {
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

func cardText(t *testing.T, c Card) string {
	t.Helper()
	data, err := CardJSON(c)
	if err != nil {
		t.Fatalf("CardJSON: %v", err)
	}
	return string(data)
}

func TestCardJSONCarriesButtonsAndValues(t *testing.T) {
	raw := cardText(t, sampleCard())
	for _, want := range []string{
		"待审批 · 写文件", "批准一次", "拒绝", "查看详情",
		`"jiaoag":"approve"`, `"jiaoag":"deny"`,
		`"approval_id":"apr_1"`, `"session_id":"ses_1"`,
		"notes/a.md", "工作区外写入需要确认",
		"回复 1 批准 / 2 拒绝",
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("卡片缺少 %q\n%s", want, raw)
		}
	}
	// 结构必须能解析回来：飞书对 JSON 形态很挑，拼错的字段名不会报错、只会静默不显示。
	var body map[string]any
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatalf("卡片 JSON 不可解析: %v", err)
	}
	if _, ok := body["elements"]; !ok {
		t.Fatalf("卡片缺少 elements: %s", raw)
	}
}

func TestCardJSONOmitsDetailButtonWithoutURLClickable(t *testing.T) {
	c := sampleCard()
	c.DetailURL = ""
	c.DetailPath = "/m/a/v1.abc" // 只有相对路径：没有主机名，点了也是 404
	raw := cardText(t, c)
	if strings.Contains(raw, "查看详情") {
		t.Fatalf("没有绝对链接时不该出现详情按钮\n%s", raw)
	}
}

func TestCardJSONTitleFollowsKind(t *testing.T) {
	cases := map[domain.ApprovalKind]string{
		domain.ApprovalDiff:     "待审批 · 写文件",
		domain.ApprovalCommand:  "待审批 · 执行命令",
		domain.ApprovalExternal: "待审批 · 外部工具",
	}
	for kind, want := range cases {
		c := sampleCard()
		c.Kind = kind
		if raw := cardText(t, c); !strings.Contains(raw, want) {
			t.Errorf("kind=%s 标题缺少 %q", kind, want)
		}
	}
}

func TestCardForPicksSummaryByKind(t *testing.T) {
	diff := CardFor(domain.ApprovalRequestedPayload{
		Kind: domain.ApprovalDiff, Path: "a.txt",
	}, "ses_1", "tsk_1", "", "")
	if diff.Summary != "a.txt" {
		t.Errorf("写入摘要应为路径，得到 %q", diff.Summary)
	}

	shell := CardFor(domain.ApprovalRequestedPayload{
		Kind: domain.ApprovalCommand, Shell: "ls | head -3", Command: []string{"sh", "-c", "ls"},
	}, "ses_1", "tsk_1", "", "")
	if shell.Summary != "ls | head -3" {
		t.Errorf("命令有 shell 时摘要应为整条命令，得到 %q", shell.Summary)
	}

	argv := CardFor(domain.ApprovalRequestedPayload{
		Kind: domain.ApprovalCommand, Command: []string{"npm", "install"},
	}, "ses_1", "tsk_1", "", "")
	if argv.Summary != "npm install" {
		t.Errorf("argv 摘要应为空格拼接，得到 %q", argv.Summary)
	}

	ext := CardFor(domain.ApprovalRequestedPayload{
		Kind: domain.ApprovalExternal, Tool: "mcp__fs__read",
		Args: `{"path":"a.txt"}`,
	}, "ses_1", "tsk_1", "https://x/m/a/t", "/m/a/t")
	if ext.Summary != `mcp__fs__read {"path":"a.txt"}` {
		t.Errorf("外部工具摘要应含工具名与参数，得到 %q", ext.Summary)
	}
	if ext.DetailURL != "https://x/m/a/t" || ext.DetailPath != "/m/a/t" {
		t.Errorf("链接未透传: %+v", ext)
	}
}

func TestParseValueMapsActions(t *testing.T) {
	item, decision, err := ParseValue(map[string]any{
		"jiaoag": ActionApprove, "approval_id": "apr_1", "session_id": "ses_1",
	})
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if item.ApprovalID != "apr_1" || item.SessionID != "ses_1" || decision != domain.DecisionAllowOnce {
		t.Fatalf("approve 解析不对: %+v %s", item, decision)
	}

	_, decision, err = ParseValue(map[string]any{
		"jiaoag": ActionDeny, "approval_id": "apr_1", "session_id": "ses_1",
	})
	if err != nil || decision != domain.DecisionDeny {
		t.Fatalf("deny 解析不对: %v %s", err, decision)
	}

	bad := []map[string]any{
		{"jiaoag": ActionApprove, "session_id": "ses_1"},
		{"jiaoag": ActionApprove, "approval_id": "apr_1"},
		{"jiaoag": "allow_session", "approval_id": "apr_1", "session_id": "ses_1"},
		{},
	}
	for _, v := range bad {
		if _, _, err := ParseValue(v); err == nil {
			t.Errorf("应报错: %+v", v)
		}
	}
}

func TestParseText(t *testing.T) {
	if d, ok := ParseText("1"); !ok || d != domain.DecisionAllowOnce {
		t.Errorf("1 应为批准一次，得到 %q %v", d, ok)
	}
	if d, ok := ParseText(" 2 "); !ok || d != domain.DecisionDeny {
		t.Errorf("2 应为拒绝，得到 %q %v", d, ok)
	}
	for _, s := range []string{"", "12", "y", "批准", "1 2"} {
		if _, ok := ParseText(s); ok {
			t.Errorf("%q 不该被当成裁决", s)
		}
	}
}

func TestPendingKeepsLatestPerChat(t *testing.T) {
	p := NewPending()
	p.Set("oc_1", Item{ApprovalID: "apr_1", SessionID: "ses_1"})
	p.Set("oc_2", Item{ApprovalID: "apr_2", SessionID: "ses_2"})
	p.Set("oc_1", Item{ApprovalID: "apr_3", SessionID: "ses_3"})

	if item, ok := p.Get("oc_1"); !ok || item.ApprovalID != "apr_3" {
		t.Fatalf("同一会话应保留最新一条，得到 %+v %v", item, ok)
	}
	if _, ok := p.Get("oc_none"); ok {
		t.Fatal("没推过卡片的会话不该有待办")
	}
	p.Forget("oc_1")
	if _, ok := p.Get("oc_1"); ok {
		t.Fatal("Forget 之后应查不到")
	}
}

func TestNewFeishuRejectsIncompleteOptions(t *testing.T) {
	cases := []FeishuOptions{
		{AppSecret: "s", ChatID: "oc_1"},
		{AppID: "cli_1", ChatID: "oc_1"},
		{AppID: "cli_1", AppSecret: "s"},
	}
	for _, opts := range cases {
		if _, err := NewFeishu(opts); err == nil {
			t.Errorf("缺字段应报错: %+v", opts)
		}
	}
	bot, err := NewFeishu(FeishuOptions{AppID: "cli_1", AppSecret: "s", ChatID: "oc_1"})
	if err != nil {
		t.Fatalf("完整配置应通过: %v", err)
	}
	bot.Close() // 没 Start 过，Close 必须安全
}
