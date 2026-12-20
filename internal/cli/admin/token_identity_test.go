package admin

import (
	"context"
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/store"
)

func TestTokenCreateWithUserAndRole(t *testing.T) {
	cfgPath := writeTokenConfig(t)

	code, out, errOut := runAdmin(t, "token", "create", "alice-laptop", "-config", cfgPath, "--user", "alice", "--role", "member")
	if code != 0 {
		t.Fatalf("create 退出码 %d, stderr=%s", code, errOut)
	}
	plain := extractToken(out)
	if plain == "" {
		t.Fatalf("没解析出明文令牌: %s", out)
	}

	db, err := store.Open(context.Background(), dbPath(cfgPath))
	if err != nil {
		t.Fatalf("打开库: %v", err)
	}
	rows, err := db.ServerTokens(context.Background())
	if err != nil {
		t.Fatalf("读令牌: %v", err)
	}
	if len(rows) != 1 || rows[0].User != "alice" || rows[0].Role != "member" {
		t.Fatalf("令牌记录不对: %+v", rows)
	}

	// list 展示用户与角色，但不泄漏明文。
	code, out, errOut = runAdmin(t, "token", "list", "-config", cfgPath)
	if code != 0 {
		t.Fatalf("list 退出码 %d, stderr=%s", code, errOut)
	}
	if !strings.Contains(out, "alice") || !strings.Contains(out, "member") {
		t.Fatalf("list 应显示用户与角色: %s", out)
	}
	if strings.Contains(out, plain) {
		t.Fatalf("list 不该输出明文令牌: %s", out)
	}

	// 非法角色直接拒绝。
	code, _, errOut = runAdmin(t, "token", "create", "bob", "-config", cfgPath, "--role", "owner")
	if code == 0 || !strings.Contains(errOut, "角色") {
		t.Fatalf("非法角色应失败并说明原因，code=%d stderr=%s", code, errOut)
	}
}
