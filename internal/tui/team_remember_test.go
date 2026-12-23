package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/protocol"
)

func TestTeamRememberCommandSendsRPC(t *testing.T) {
	m := newModel(t)
	tr := &recTransport{}
	m.conn = tr

	m.input = "/team-remember 先跑 make check"
	_, cmd := m.handleKey(keyMsg("enter"))
	if m.input != "" {
		t.Fatalf("命令执行后输入行应清空，实际 %q", m.input)
	}
	if cmd == nil {
		t.Fatal("应返回发送命令")
	}
	cmd()

	env := tr.last(t, protocol.TypeTeamRemember)
	var p protocol.TeamRememberPayload
	if err := env.Decode(&p); err != nil {
		t.Fatal(err)
	}
	if p.SessionID != "ses_1" || p.Text != "先跑 make check" {
		t.Fatalf("载荷 = %+v", p)
	}
}

func TestTeamRememberCommandWithoutArgsShowsUsage(t *testing.T) {
	m := newModel(t)
	tr := &recTransport{}
	m.conn = tr

	m.input = "/team-remember"
	_, cmd := m.handleKey(keyMsg("enter"))
	if cmd != nil {
		t.Fatal("没有参数不该发帧")
	}
	if !strings.Contains(strings.Join(m.dialog, "\n"), "用法") {
		t.Fatalf("应提示用法：%v", m.dialog)
	}
}

func TestTeamRememberBlockedInReadOnlyView(t *testing.T) {
	m := newModel(t)
	tr := &recTransport{}
	m.conn = tr
	m.user = "bob"
	m.sessionOwner = "alice"
	m.sessionShared = true

	m.input = "/team-remember 只读也能改吗"
	_, cmd := m.handleKey(keyMsg("enter"))
	if cmd != nil || len(tr.sent) != 0 {
		t.Fatalf("只读视图不该发帧，实际 %+v", tr.sent)
	}
	if !strings.Contains(strings.Join(m.dialog, "\n"), "只读") {
		t.Fatalf("应提示只读：%v", m.dialog)
	}
}

func TestTeamRememberedFrameShowsResult(t *testing.T) {
	m := newModel(t)
	payload, err := json.Marshal(protocol.TeamRememberedPayload{
		Path:  "team.dir/memory.md",
		Entry: "- 2026-12-21: 先跑 make check",
	})
	if err != nil {
		t.Fatal(err)
	}
	m.handleEnvelope(protocol.Envelope{Type: protocol.TypeTeamRemembered, Payload: payload})
	if !strings.Contains(strings.Join(m.dialog, "\n"), "已追加到 team.dir/memory.md") {
		t.Fatalf("回帧没有显示追加结果：%v", m.dialog)
	}
}

func TestCommandHintsIncludeTeamRemember(t *testing.T) {
	for _, h := range commandHints {
		if h.name == "/team-remember" {
			return
		}
	}
	t.Fatal("命令补全缺少 /team-remember")
}
