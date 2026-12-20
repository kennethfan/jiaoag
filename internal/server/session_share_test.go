package server

import (
	"testing"

	"github.com/kennethfan/jiaoag/internal/config"
	"github.com/kennethfan/jiaoag/internal/protocol"
)

func TestSessionShareOverWS(t *testing.T) {
	cfg := tokenConfig(t,
		config.ServerToken{Name: "alice", Value: "alice-token", User: "alice", Role: config.RoleMember},
		config.ServerToken{Name: "ci", Value: "ci-token", User: "ci", Role: config.RoleViewer},
	)
	ts, _ := newTokenServer(t, cfg)
	url := wsURL(ts)

	conn := dial(t, url, "alice-token")
	_ = readEnvelope(t, conn) // hello
	send(t, conn, protocol.TypeClientHello, protocol.ClientHelloPayload{ClientVersion: "test", ProtocolVersion: protocol.Version})
	send(t, conn, protocol.TypeSessionCreate, protocol.SessionCreatePayload{Workspace: t.TempDir(), Title: "共享测试"})
	created := readEnvelope(t, conn)
	if created.Type != protocol.TypeSessionCreated {
		t.Fatalf("session.create 返回 %s", created.Type)
	}
	var sess protocol.SessionPayload
	if err := created.Decode(&sess); err != nil {
		t.Fatalf("解码 session.created: %v", err)
	}
	if sess.Owner != "alice" || sess.Shared {
		t.Fatalf("新会话 owner/shared = %q/%v", sess.Owner, sess.Shared)
	}

	send(t, conn, protocol.TypeSessionShare, protocol.SessionSharePayload{SessionID: sess.ID, Shared: true})
	updated := readEnvelope(t, conn)
	if updated.Type != protocol.TypeSessionUpdated {
		t.Fatalf("session.share 返回 %s，期望 session.updated", updated.Type)
	}
	var after protocol.SessionPayload
	if err := updated.Decode(&after); err != nil {
		t.Fatalf("解码共享回执: %v", err)
	}
	if !after.Shared || after.Owner != "alice" {
		t.Fatalf("回执里共享未打开：%+v", after)
	}

	// viewer 令牌写共享命令仍被只读拦截。
	viewer := dial(t, url, "ci-token")
	_ = readEnvelope(t, viewer)
	send(t, viewer, protocol.TypeClientHello, protocol.ClientHelloPayload{ClientVersion: "test", ProtocolVersion: protocol.Version})
	send(t, viewer, protocol.TypeSessionShare, protocol.SessionSharePayload{SessionID: sess.ID, Shared: false})
	reply := readEnvelope(t, viewer)
	if reply.Type != protocol.TypeError {
		t.Fatalf("viewer 调 session.share 应回 error，实际 %s", reply.Type)
	}
	var p protocol.ErrorPayload
	if err := reply.Decode(&p); err != nil {
		t.Fatalf("解码错误帧: %v", err)
	}
	if p.Code != protocol.CodeForbidden {
		t.Fatalf("错误码 = %s，期望 forbidden", p.Code)
	}
}
