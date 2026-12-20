package tui

import (
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/protocol"
)

func sharedCreatedFrame(t *testing.T, id, owner string, shared bool) protocol.Envelope {
	t.Helper()
	env, err := protocol.New(protocol.TypeSessionCreated, protocol.SessionPayload{
		ID: id, Title: "标题", Owner: owner, Shared: shared,
	})
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func TestShareCommandsSendFrames(t *testing.T) {
	m := newModel(t)
	m.openTab("ses_1", "会话", "", "")
	typeText(t, m, "/share")
	_, cmd := m.Update(keyMsg("enter"))
	if cmd == nil {
		t.Fatal("/share 应发送 session.share")
	}
	if m.input != "" {
		t.Fatalf("命令提交后输入行应清空，实际 %q", m.input)
	}

	// 回执（session.updated）更新共享状态并提示一次。
	env, err := protocol.New(protocol.TypeSessionUpdated, protocol.SessionPayload{ID: "ses_1", Shared: true, Owner: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	m.handleEnvelope(env)
	if !m.sessionShared || m.sessionOwner != "alice" {
		t.Fatalf("回执后 sessionShared=%v owner=%q", m.sessionShared, m.sessionOwner)
	}
	dialog := strings.Join(m.dialog, "\n")
	if !strings.Contains(dialog, "会话已共享") {
		t.Fatalf("应提示会话已共享：%v", m.dialog)
	}

	// 模型切换也回 session.updated（shared 不变）：不该再打一遍共享提示。
	before := strings.Count(strings.Join(m.dialog, "\n"), "会话已共享")
	env2, err := protocol.New(protocol.TypeSessionUpdated, protocol.SessionPayload{ID: "ses_1", Shared: true, Owner: "alice", Provider: "p", Model: "m2"})
	if err != nil {
		t.Fatal(err)
	}
	m.handleEnvelope(env2)
	if got := strings.Count(strings.Join(m.dialog, "\n"), "会话已共享"); got != before {
		t.Fatalf("共享状态未变化时不该重复提示：%d → %d", before, got)
	}

	typeText(t, m, "/unshare")
	if _, cmd := m.Update(keyMsg("enter")); cmd == nil {
		t.Fatal("/unshare 应发送 session.share")
	}
	env3, err := protocol.New(protocol.TypeSessionUpdated, protocol.SessionPayload{ID: "ses_1", Shared: false, Owner: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	m.handleEnvelope(env3)
	if m.sessionShared {
		t.Fatal("撤回共享后 sessionShared 应为 false")
	}
	if !strings.Contains(strings.Join(m.dialog, "\n"), "已取消共享") {
		t.Fatalf("应提示已取消共享：%v", m.dialog)
	}
}

func TestReadOnlyViewRules(t *testing.T) {
	m := newModel(t)
	cases := []struct {
		name   string
		user   string
		owner  string
		shared bool
		want   bool
	}{
		{"私有自己的会话", "alice", "alice", false, false},
		{"共享自己的会话", "alice", "alice", true, false},
		{"共享别人的会话", "bob", "alice", true, true},
		{"私有别人的会话", "bob", "alice", false, false},
		{"无主旧会话", "bob", "", true, false},
	}
	for _, tc := range cases {
		m.user, m.sessionOwner, m.sessionShared = tc.user, tc.owner, tc.shared
		if got := m.readOnlyView(); got != tc.want {
			t.Fatalf("%s: readOnlyView=%v，期望 %v", tc.name, got, tc.want)
		}
	}
}

func TestReadOnlyViewBlocksComposerAndApproval(t *testing.T) {
	m := newModel(t)
	m.width, m.height = 120, 30
	m.user = "bob"
	m.sessionOwner = "alice"
	m.sessionShared = true
	if view := stripANSI(m.View().Content); !strings.Contains(view, "只读查看") {
		t.Fatal("只读共享会话的输入框应显示只读说明")
	}
	typeText(t, m, "hello")
	if _, cmd := m.Update(keyMsg("enter")); cmd != nil {
		t.Fatal("只读视图下回车不该提交任务")
	}
	if !strings.Contains(strings.Join(m.dialog, "\n"), "只读查看") {
		t.Fatalf("应提示只读查看：%v", m.dialog)
	}

	// 审批面板：按钮区换成只读说明，y 不能裁决。
	m.approval = &approvalView{id: "apr_1", kind: string(domain.ApprovalDiff), path: "a.txt", diff: "@@ -1 +1 @@\n-a\n+b\n"}
	if got := stripANSI(m.renderApprovalButtons(m.approval)); !strings.Contains(got, "只读查看") {
		t.Fatalf("只读视图的审批面板不该给裁决按钮：%q", got)
	}
	if _, cmd := m.Update(keyMsg("y")); cmd != nil {
		t.Fatal("只读视图下 y 不该裁决审批")
	}
	if !strings.Contains(strings.Join(m.dialog, "\n"), "审批只能由会话所有者裁决") {
		t.Fatalf("应提示审批归所有者：%v", m.dialog)
	}
}

func TestSessionCreatedCarriesShareAndOwner(t *testing.T) {
	m := newModel(t)
	m.user = "bob"
	m.handleEnvelope(sharedCreatedFrame(t, "ses_2", "alice", true))
	if m.sessionID != "ses_2" || m.sessionOwner != "alice" || !m.sessionShared {
		t.Fatalf("session.created 后 id=%q owner=%q shared=%v", m.sessionID, m.sessionOwner, m.sessionShared)
	}
	if !m.readOnlyView() {
		t.Fatal("bob 看 alice 共享的会话应为只读视图")
	}
}

func TestTabKeepsShareStateAcrossSwitch(t *testing.T) {
	m := newModel(t)
	m.openTab("ses_1", "自己的", "", "")
	m.openTab("ses_2", "共享的", "", "")
	m.setTabShare("ses_2", true, "alice")
	m.user = "bob"
	if _, _ = m.activateTab("ses_2", ""); m.sessionOwner != "alice" || !m.sessionShared {
		t.Fatalf("切到共享标签后应恢复共享状态：owner=%q shared=%v", m.sessionOwner, m.sessionShared)
	}
	if _, _ = m.activateTab("ses_1", ""); m.sessionShared {
		t.Fatal("切回自己的标签后不该处于共享只读状态")
	}
}
