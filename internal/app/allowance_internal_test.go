package app

import (
	"context"
	"testing"
	"time"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/event"
	"github.com/kennethfan/jiaoag/internal/store"
)

// newAllowanceApp 建一个只有库的 App：sessionApproved 只读库，不需要运行时。
func newAllowanceApp(t *testing.T) (*App, *store.Store) {
	t.Helper()
	db, err := store.Open(context.Background(), t.TempDir()+"/jiaoag.db")
	if err != nil {
		t.Fatalf("打开库: %v", err)
	}
	a := New(db, event.NewHub())
	t.Cleanup(func() { _ = a.Close() })
	return a, db
}

func TestSessionApprovedCoversSameSubcommandOnly(t *testing.T) {
	a, db := newAllowanceApp(t)
	ctx := context.Background()
	now := domain.Now()
	expires := now.Add(time.Hour)

	// 模拟用户对 `go build ./...` 按了「本会话内同类都批准」。
	if err := db.RememberSessionApproval(ctx, "ses_1", "scope:cmd|go build", "命令 go build", now, expires); err != nil {
		t.Fatalf("写放行: %v", err)
	}

	approve := []byte(`{"argv":["go","build","./internal/..."]}`)
	if !a.sessionApproved(ctx, "ses_1", "run_command", approve, now) {
		t.Fatal("同一子命令的其它参数应被放行")
	}
	// 同程序不同子命令：不该放行。
	if a.sessionApproved(ctx, "ses_1", "run_command", []byte(`{"argv":["go","test","./..."]}`), now) {
		t.Fatal("go test 与 go build 不是同类操作")
	}
	// shell 形态永远只精确。
	if a.sessionApproved(ctx, "ses_1", "run_command", []byte(`{"shell":"go build ./..."}`), now) {
		t.Fatal("shell 形态不该被同类放行覆盖")
	}
	// 别的会话不共享。
	if a.sessionApproved(ctx, "ses_2", "run_command", approve, now) {
		t.Fatal("放行只在原会话内有效")
	}
}

func TestSessionApprovedExactKeyStillWorks(t *testing.T) {
	a, db := newAllowanceApp(t)
	ctx := context.Background()
	now := domain.Now()

	// 读类工具没有同类键：只写精确键也必须命中。
	args := []byte(`{"pattern":"TODO"}`)
	if err := db.RememberSessionApproval(ctx, "ses_1", approvalKey("grep", args),
		"grep TODO", now, now.Add(time.Hour)); err != nil {
		t.Fatalf("写放行: %v", err)
	}
	if !a.sessionApproved(ctx, "ses_1", "grep", args, now) {
		t.Fatal("精确键应命中")
	}
	if a.sessionApproved(ctx, "ses_1", "grep", []byte(`{"pattern":"FIXME"}`), now) {
		t.Fatal("grep 不放宽，其它参数应重新询问")
	}
}

func TestSessionApprovedIgnoresSensitiveWriteScope(t *testing.T) {
	a, db := newAllowanceApp(t)
	ctx := context.Background()
	now := domain.Now()

	// 敏感路径根本没有同类键：即使用户批准过 .env，也只精确命中。
	writeArgs := []byte(`{"path":"config/.env","content":"X=1"}`)
	if err := db.RememberSessionApproval(ctx, "ses_1", approvalKey("write_file", writeArgs),
		"write_file config/.env", now, now.Add(time.Hour)); err != nil {
		t.Fatalf("写放行: %v", err)
	}
	if a.sessionApproved(ctx, "ses_1", "write_file", []byte(`{"path":"config/.env.local","content":"X=1"}`), now) {
		t.Fatal("敏感路径不该被同类放行覆盖")
	}
}
