package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/protocol"
)

// recTransport 记录 TUI 发出的帧，用来断言会话附加提示的请求内容。
type recTransport struct{ sent []protocol.Envelope }

func (r *recTransport) Send(env protocol.Envelope) error {
	r.sent = append(r.sent, env)
	return nil
}

func (r *recTransport) Read() (protocol.Envelope, error) { select {} }
func (r *recTransport) Close() error                     { return nil }

func (r *recTransport) last(t *testing.T, typ string) protocol.Envelope {
	t.Helper()
	for i := len(r.sent) - 1; i >= 0; i-- {
		if r.sent[i].Type == typ {
			return r.sent[i]
		}
	}
	t.Fatalf("没有发出 %s，实际 %v", typ, r.sent)
	return protocol.Envelope{}
}

func TestPromptCommandSendsSessionPrompt(t *testing.T) {
	m := newModel(t)
	tr := &recTransport{}
	m.conn = tr

	m.input = "/prompt 只改 docs/，不要碰代码"
	_, cmd := m.handleKey(keyMsg("enter"))
	if m.input != "" {
		t.Fatalf("命令执行后输入行应清空，实际 %q", m.input)
	}
	if cmd == nil {
		t.Fatal("应返回发送命令")
	}
	cmd()

	env := tr.last(t, protocol.TypeSessionPrompt)
	var p protocol.SessionPromptPayload
	if err := env.Decode(&p); err != nil {
		t.Fatal(err)
	}
	if p.SessionID != "ses_1" || p.Text != "只改 docs/，不要碰代码" {
		t.Fatalf("载荷 = %+v", p)
	}
}

func TestPromptCommandWithoutArgsShowsCurrent(t *testing.T) {
	m := newModel(t)
	m.sessionPrompt = "只改 docs/"

	m.input = "/prompt"
	_, cmd := m.handleKey(keyMsg("enter"))
	if cmd != nil {
		t.Fatal("只查看不该发帧")
	}
	if !strings.Contains(strings.Join(m.dialog, "\n"), "只改 docs/") {
		t.Fatalf("没有显示当前附加提示：%v", m.dialog)
	}
}

func TestPromptCommandDashClears(t *testing.T) {
	m := newModel(t)
	tr := &recTransport{}
	m.conn = tr
	m.sessionPrompt = "旧的"

	m.input = "/prompt -"
	_, cmd := m.handleKey(keyMsg("enter"))
	if cmd == nil {
		t.Fatal("清空也要发帧")
	}
	cmd()
	var p protocol.SessionPromptPayload
	if err := tr.last(t, protocol.TypeSessionPrompt).Decode(&p); err != nil {
		t.Fatal(err)
	}
	if p.Text != "" {
		t.Fatalf("清空应发空文本，实际 %q", p.Text)
	}
}

// 回帧与事件两条路径都要更新字段：另一个客户端改了提示，本端也得知道。
func TestSessionPromptedFrameAndEventUpdateField(t *testing.T) {
	m := newModel(t)

	payload, err := json.Marshal(protocol.SessionPayload{ID: "ses_1", PromptAppend: "来自回帧"})
	if err != nil {
		t.Fatal(err)
	}
	m.handleEnvelope(protocol.Envelope{Type: protocol.TypeSessionPrompted, Payload: payload})
	if m.sessionPrompt != "来自回帧" {
		t.Fatalf("回帧后字段 = %q", m.sessionPrompt)
	}

	body, err := json.Marshal(domain.SessionPromptedPayload{Text: "来自事件"})
	if err != nil {
		t.Fatal(err)
	}
	m.handleEvent(eventEnvelope(t, 7, domain.EventSessionPrompted, json.RawMessage(body)))
	if m.sessionPrompt != "来自事件" {
		t.Fatalf("事件后字段 = %q", m.sessionPrompt)
	}
}
