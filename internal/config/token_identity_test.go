package config

import (
	"strings"
	"testing"
)

func TestServerTokenRolesAndIdentity(t *testing.T) {
	cfg := &Config{
		Server: Server{
			Listen: "127.0.0.1:8787",
			Token:  "legacy",
			Tokens: []ServerToken{
				{Name: "alice", Value: "a", User: " alice ", Role: RoleMember},
				{Name: "bob", Value: "b", User: "bob", Role: RoleAdmin},
				{Name: "ci", Value: "c", Role: RoleViewer},
				{Name: "ro", Value: "d", ReadOnly: true},
				{Name: "conflict", Value: "e", ReadOnly: true, Role: RoleAdmin},
			},
		},
	}
	cfg.applyDefaults()
	if err := withProvider(cfg).ValidateServer(); err != nil {
		t.Fatalf("ValidateServer: %v", err)
	}

	all := cfg.Server.AllTokens()
	if len(all) != 6 {
		t.Fatalf("AllTokens 条数 = %d", len(all))
	}
	// 旧 server.token 兼容为 default 用户 + admin 角色。
	legacy := all[0]
	if legacy.Name != "default" || legacy.User != "default" || legacy.EffectiveRole() != RoleAdmin {
		t.Fatalf("旧 token 应视作 default/admin，实际 %+v", legacy)
	}
	if legacy.EffectiveReadOnly() {
		t.Fatal("旧 token 不该是只读")
	}
	byName := map[string]ServerToken{}
	for _, tok := range all {
		byName[tok.Name] = tok
	}
	if got := byName["alice"]; got.EffectiveRole() != RoleMember || got.EffectiveReadOnly() {
		t.Fatalf("alice = %+v", got)
	}
	if got := byName["bob"]; got.EffectiveRole() != RoleAdmin {
		t.Fatalf("bob = %+v", got)
	}
	if got := byName["ci"]; got.EffectiveRole() != RoleViewer || !got.EffectiveReadOnly() {
		t.Fatalf("ci = %+v", got)
	}
	if got := byName["ro"]; got.EffectiveRole() != RoleViewer || !got.EffectiveReadOnly() {
		t.Fatalf("旧的 read_only 令牌应推断为 viewer，实际 %+v", got)
	}
	// read_only 与 admin 冲突时取更严格的一档：viewer。
	if got := byName["conflict"]; got.EffectiveRole() != RoleViewer || !got.EffectiveReadOnly() {
		t.Fatalf("read_only 与 role 冲突时应按 viewer，实际 %+v", got)
	}
}

func TestServerTokenRoleValidation(t *testing.T) {
	cfg := &Config{
		Server: Server{
			Listen: "127.0.0.1:8787",
			Tokens: []ServerToken{{Name: "a", Value: "x", Role: "owner"}},
		},
	}
	cfg.applyDefaults()
	err := withProvider(cfg).ValidateServer()
	if err == nil || !strings.Contains(err.Error(), "server.tokens[0].role") {
		t.Fatalf("非法角色应报错并指出字段，实际 %v", err)
	}
}

func TestClientTokenSkipsViewerRole(t *testing.T) {
	cfg := &Config{
		Server: Server{
			Listen: "127.0.0.1:8787",
			Tokens: []ServerToken{
				{Name: "ci", Value: "c", User: "ci", Role: RoleViewer},
				{Name: "alice", Value: "a", User: "alice", Role: RoleMember},
			},
		},
	}
	cfg.applyDefaults()
	if err := withProvider(cfg).ValidateServer(); err != nil {
		t.Fatalf("ValidateServer: %v", err)
	}
	secret, err := cfg.Server.ClientToken()
	if err != nil {
		t.Fatalf("ClientToken: %v", err)
	}
	if got, _ := secret.Resolve(); got != "a" {
		t.Fatalf("应跳过 viewer 角色选第一个可写令牌，实际 %q", got)
	}

	// 只有 viewer 角色的令牌时没有可写令牌可用。
	only := &Config{
		Server: Server{
			Listen: "127.0.0.1:8787",
			Tokens: []ServerToken{{Name: "ci", Value: "c", Role: RoleViewer}},
		},
	}
	only.applyDefaults()
	if err := withProvider(only).ValidateServer(); err != nil {
		t.Fatalf("ValidateServer: %v", err)
	}
	if _, err := only.Server.ClientToken(); err == nil || !strings.Contains(err.Error(), "可写") {
		t.Fatalf("只有 viewer 令牌时应报没有可写令牌，实际 %v", err)
	}
}
