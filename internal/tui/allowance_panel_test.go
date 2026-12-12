package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/kennethfan/jiaoag/internal/protocol"
)

func allowanceFrame(t *testing.T, entries ...protocol.AllowanceEntry) protocol.Envelope {
	t.Helper()
	env, err := protocol.New(protocol.TypeAllowanceListResult,
		protocol.AllowanceListResultPayload{Entries: entries})
	if err != nil {
		t.Fatalf("构造 allowance.list.result: %v", err)
	}
	return env
}

func sampleAllowance(key, label string) protocol.AllowanceEntry {
	return protocol.AllowanceEntry{
		Key:       key,
		Label:     label,
		ExpiresAt: time.Now().Add(2 * time.Hour).UnixMilli(),
	}
}

func TestAllowCommandAsksForList(t *testing.T) {
	m := newModel(t)
	typeText(t, m, "/allow")
	next, cmd := m.Update(keyMsg("enter"))
	if cmd == nil {
		t.Fatal("/allow 应该发请求")
	}
	if got := next.(*Model); got.allowancePanel != nil {
		t.Fatal("拿到结果之前不该开面板")
	}
	if !strings.Contains(strings.Join(m.dialog, "\n"), "正在获取本会话的放行列表") {
		t.Fatalf("缺少等待提示: %v", m.dialog)
	}
}

func TestAllowancePanelListsScopeAndExpiry(t *testing.T) {
	m := newModel(t)
	m.handleEnvelope(allowanceFrame(t,
		sampleAllowance("scope:cmd|go build", "命令 go build"),
		sampleAllowance("abc123", "write_file a.txt"),
	))
	if m.allowancePanel == nil {
		t.Fatal("allowance.list.result 应该打开面板")
	}
	view := m.renderAllowancePanel()
	for _, want := range []string{"本会话放行（2 条）", "命令 go build", "同类 cmd|go build", "精确", "剩余"} {
		if !strings.Contains(view, want) {
			t.Errorf("面板缺少 %q\n%s", want, view)
		}
	}
}

func TestAllowancePanelEmptyListDoesNotOpen(t *testing.T) {
	m := newModel(t)
	m.handleEnvelope(allowanceFrame(t))
	if m.allowancePanel != nil {
		t.Fatal("空列表不该开面板")
	}
	if !strings.Contains(strings.Join(m.dialog, "\n"), "没有放行记录") {
		t.Fatalf("缺少提示: %v", m.dialog)
	}
}

func TestAllowanceRevokeNeedsTwoPressesAndSends(t *testing.T) {
	m := newModel(t)
	m.handleEnvelope(allowanceFrame(t, sampleAllowance("scope:cmd|go build", "命令 go build")))

	// 第一次只提醒，不发帧。
	_, cmd := m.Update(keyMsg("d"))
	if cmd != nil {
		t.Fatal("第一次按 d 不该发撤销请求")
	}
	if m.allowancePanel.confirm != "d" {
		t.Fatalf("应进入确认状态，实际 %q", m.allowancePanel.confirm)
	}

	next, cmd := m.Update(keyMsg("d"))
	if cmd == nil {
		t.Fatal("第二次按 d 应发撤销请求")
	}
	if got := next.(*Model); got.allowancePanel.confirm != "" {
		t.Fatalf("确认状态应清空，实际 %q", got.allowancePanel.confirm)
	}
}

func TestAllowanceRevokedRefreshesAndReports(t *testing.T) {
	m := newModel(t)
	env, err := protocol.New(protocol.TypeAllowanceRevoked,
		protocol.AllowanceRevokedPayload{Key: "scope:cmd|go build", Removed: true})
	if err != nil {
		t.Fatalf("构造 allowance.revoked: %v", err)
	}
	cmd := m.handleEnvelope(env)
	if cmd == nil {
		t.Fatal("撤销之后应重新拉一次列表")
	}
	if !strings.Contains(strings.Join(m.dialog, "\n"), "已撤销放行") {
		t.Fatalf("缺少提示: %v", m.dialog)
	}
}

func TestApprovalButtonShowsScope(t *testing.T) {
	m := newModel(t)
	view := &approvalView{id: "apr_1", kind: "command"}
	if got := m.renderApprovalButtons(view); !strings.Contains(got, "本会话内仅此一条") {
		t.Fatalf("没有范围时应说明只批一条: %s", got)
	}
	view.scope = "命令 go build"
	if got := m.renderApprovalButtons(view); !strings.Contains(got, "本会话内命令 go build同类都批准") {
		t.Fatalf("有范围时应写进按钮: %s", got)
	}
}
