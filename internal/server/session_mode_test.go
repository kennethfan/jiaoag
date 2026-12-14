package server

import (
	"testing"

	"github.com/kennethfan/jiaoag/internal/config"
	"github.com/kennethfan/jiaoag/internal/protocol"
)

// session.mode 的整链路：路由、rpc 校验、回包类型。
func TestSessionModeRoundTripOverWS(t *testing.T) {
	ts := newModelsServer(t, config.Provider{Name: "agnes", Type: "openai", BaseURL: "http://127.0.0.1:1", Model: "m"})
	conn, sessionID := modelsSession(t, ts)

	cases := []struct{ in, want string }{
		{"plan", "plan"},
		{"code", "code"},
		{"work", "work"},
	}
	for _, tc := range cases {
		env, err := protocol.New(protocol.TypeSessionMode, protocol.SessionModePayload{
			SessionID: sessionID,
			Mode:      tc.in,
		})
		if err != nil {
			t.Fatalf("构造 session.mode: %v", err)
		}
		write(t, conn, env)

		reply := readEnvelope(t, conn)
		if reply.Type != protocol.TypeSessionModeSet {
			t.Fatalf("%s 的回复类型 = %s，期望 %s", tc.in, reply.Type, protocol.TypeSessionModeSet)
		}
		var p protocol.SessionPayload
		if err := reply.Decode(&p); err != nil {
			t.Fatalf("解码 session.mode.set: %v", err)
		}
		if p.Mode != tc.want {
			t.Fatalf("模式 = %q，期望 %q", p.Mode, tc.want)
		}
	}

	// 非法档位必须是 bad_request，而不是被静默当成 work。
	bad, err := protocol.New(protocol.TypeSessionMode, protocol.SessionModePayload{
		SessionID: sessionID,
		Mode:      "auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	write(t, conn, bad)
	reply := readEnvelope(t, conn)
	if reply.Type != protocol.TypeError {
		t.Fatalf("非法模式应回 error，实际 %s", reply.Type)
	}
}
