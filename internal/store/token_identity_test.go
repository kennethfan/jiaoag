package store_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/store"
)

func TestServerTokenIdentityRoundTrip(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "jiaoag.db"))
	if err != nil {
		t.Fatalf("打开数据库: %v", err)
	}
	defer db.Close()

	if err := db.CreateServerTokenWithIdentity(ctx, "alice", "h-alice", false, "alice", "member"); err != nil {
		t.Fatalf("创建 alice: %v", err)
	}
	// read_only 与 admin 冲突时按 viewer 落库（取更严格的一档）。
	if err := db.CreateServerTokenWithIdentity(ctx, "conflict", "h-conflict", true, "ci", "admin"); err != nil {
		t.Fatalf("创建 conflict: %v", err)
	}
	// 旧接口创建的令牌没有身份字段。
	if err := db.CreateServerToken(ctx, "old", "h-old", true); err != nil {
		t.Fatalf("创建 old: %v", err)
	}
	if err := db.CreateServerTokenWithIdentity(ctx, "bad", "h-bad", false, "x", "owner"); err == nil ||
		!strings.Contains(err.Error(), "角色") {
		t.Fatalf("非法角色应报错，实际 %v", err)
	}

	rows, err := db.ServerTokens(ctx)
	if err != nil {
		t.Fatalf("ServerTokens: %v", err)
	}
	got := map[string]store.ServerToken{}
	for _, r := range rows {
		got[r.Name] = r
	}
	if r := got["alice"]; r.User != "alice" || r.Role != "member" || r.ReadOnly {
		t.Fatalf("alice = %+v", r)
	}
	if r := got["conflict"]; r.Role != "viewer" || !r.ReadOnly {
		t.Fatalf("conflict 应按 viewer 落库，实际 %+v", r)
	}
	if r := got["old"]; r.User != "" || r.Role != "" || !r.ReadOnly {
		t.Fatalf("旧令牌不应被填上身份，实际 %+v", r)
	}
}
