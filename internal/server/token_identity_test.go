package server

import (
	"context"
	"testing"

	"github.com/kennethfan/jiaoag/internal/config"
	"github.com/kennethfan/jiaoag/internal/protocol"
	"github.com/kennethfan/jiaoag/internal/store"
)

func helloOf(t *testing.T, url, token string) protocol.HelloPayload {
	t.Helper()
	conn := dial(t, url, token)
	env := readEnvelope(t, conn)
	if env.Type != protocol.TypeHello {
		t.Fatalf("首帧是 %s，期望 hello", env.Type)
	}
	var hello protocol.HelloPayload
	if err := env.Decode(&hello); err != nil {
		t.Fatalf("解码 hello: %v", err)
	}
	return hello
}

func TestHelloCarriesTokenIdentity(t *testing.T) {
	cfg := tokenConfig(t,
		config.ServerToken{Name: "alice", Value: "alice-token", User: "alice", Role: config.RoleMember},
		config.ServerToken{Name: "ci", Value: "ci-token", User: "ci", Role: config.RoleViewer},
	)
	ts, _ := newTokenServer(t, cfg)
	url := wsURL(ts)

	alice := helloOf(t, url, "alice-token")
	if alice.User != "alice" || alice.Role != config.RoleMember {
		t.Fatalf("alice 的 hello 身份 = %+v", alice)
	}
	ci := helloOf(t, url, "ci-token")
	if ci.User != "ci" || ci.Role != config.RoleViewer {
		t.Fatalf("ci 的 hello 身份 = %+v", ci)
	}

	// viewer 角色依然被拦写：与旧的 read_only 行为一致。
	conn := dial(t, url, "ci-token")
	_ = readEnvelope(t, conn) // hello
	send(t, conn, protocol.TypeClientHello, protocol.ClientHelloPayload{ClientVersion: "test", ProtocolVersion: protocol.Version})
	send(t, conn, protocol.TypeTaskSubmit, map[string]string{})
	env := readEnvelope(t, conn)
	if env.Type != protocol.TypeError {
		t.Fatalf("viewer 提交任务应被拒，实际回 %s", env.Type)
	}
	var p protocol.ErrorPayload
	if err := env.Decode(&p); err != nil {
		t.Fatalf("解错误帧: %v", err)
	}
	if p.Code != protocol.CodeForbidden {
		t.Fatalf("错误码 = %s，期望 forbidden", p.Code)
	}
}

func TestLegacyTokenHelloIsDefaultAdmin(t *testing.T) {
	cfg := &config.Config{
		Server:  config.Server{Listen: "127.0.0.1:0", Token: "legacy-token"},
		Storage: config.Storage{DBPath: t.TempDir() + "/jiaoag.db", OutputDir: t.TempDir()},
	}
	ts, _ := newTokenServer(t, cfg)
	hello := helloOf(t, wsURL(ts), "legacy-token")
	if hello.User != "default" || hello.Role != config.RoleAdmin {
		t.Fatalf("旧 server.token 的 hello 身份 = %+v，应为 default/admin", hello)
	}
}

func TestReloadTokensCarriesIdentityFromDB(t *testing.T) {
	cfg := tokenConfig(t, config.ServerToken{Name: "seed", Value: "seed-token"})
	ts, srv := newTokenServer(t, cfg)

	db, err := store.Open(context.Background(), cfg.Storage.DBPath)
	if err != nil {
		t.Fatalf("打开数据库: %v", err)
	}
	defer db.Close()
	if err := db.CreateServerTokenWithIdentity(context.Background(), "dana", HashToken("dana-token"), false, "dana", config.RoleAdmin); err != nil {
		t.Fatalf("建库令牌: %v", err)
	}
	if err := srv.ReloadTokens(context.Background()); err != nil {
		t.Fatalf("ReloadTokens: %v", err)
	}
	hello := helloOf(t, wsURL(ts), "dana-token")
	if hello.User != "dana" || hello.Role != config.RoleAdmin {
		t.Fatalf("库令牌的 hello 身份 = %+v，应为 dana/admin", hello)
	}
}
