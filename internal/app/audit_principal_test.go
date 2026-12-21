package app_test

import (
	"context"
	"testing"

	"github.com/kennethfan/jiaoag/internal/app"
	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/llm"
	"github.com/kennethfan/jiaoag/internal/tools"
	"github.com/kennethfan/jiaoag/internal/workspace"
)

func findAudit(records []domain.AuditRecord, action string) (domain.AuditRecord, bool) {
	for _, r := range records {
		if r.Action == action {
			return r, true
		}
	}
	return domain.AuditRecord{}, false
}

func TestAuditPrincipalFromOwnerAndApprover(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	provider := &roundProvider{rounds: []func(func(llm.Chunk) error) error{
		writeToolRound("call_a", "out.txt", "attributed content"),
		textRound("写好了"),
	}}
	a := newApp(t)
	configureWriteRuntime(t, a, provider)

	sess, err := a.CreateSessionOwned(ctx, "alice", dir, "p", "m", "归因")
	if err != nil {
		t.Fatalf("CreateSessionOwned: %v", err)
	}
	task, err := a.SubmitTask(ctx, sess.ID, "写个文件")
	if err != nil {
		t.Fatalf("SubmitTask: %v", err)
	}
	approvalID := waitApproval(t, a, sess.ID)
	if err := a.ResolveApprovalBy(ctx, sess.ID, approvalID, domain.DecisionAllowOnce, "", "aaron"); err != nil {
		t.Fatalf("ResolveApprovalBy: %v", err)
	}
	if done := waitTerminal(t, a, task.ID); done.Status != domain.TaskCompleted {
		t.Fatalf("终态 = %s（%s）", done.Status, done.Error)
	}

	approval, err := a.GetApproval(ctx, approvalID)
	if err != nil {
		t.Fatalf("GetApproval: %v", err)
	}
	if approval.ResolvedBy != "aaron" {
		t.Fatalf("resolved_by = %q，期望 aaron", approval.ResolvedBy)
	}

	records, err := a.ListAudit(ctx, 0, 100)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	written, ok := findAudit(records, "write.applied")
	if !ok {
		t.Fatalf("缺少 write.applied 审计：%+v", records)
	}
	if written.Actor != "user" || written.Principal != "alice" {
		t.Fatalf("write.applied actor/principal = %q/%q，期望 user/alice", written.Actor, written.Principal)
	}
}

func TestPolicyAuditLeavesPrincipalEmpty(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	provider := &roundProvider{rounds: []func(func(llm.Chunk) error) error{
		writeToolRound("call_p", "auto.txt", "auto content"),
		textRound("写好了"),
	}}
	a := newApp(t)
	// write_approval=workspace：普通写入自动应用，审计 actor=policy。
	if err := a.ConfigureRuntime(app.RuntimeDeps{
		Provider: func(domain.Session) (llm.Provider, string, error) {
			return provider, "test-model", nil
		},
		Tools: func(ws *workspace.Workspace, env tools.RuntimeEnv) (*tools.Registry, error) {
			return tools.NewRegistry(
				tools.NewReadFile(ws), tools.NewGrep(ws), tools.NewGlob(ws),
				tools.NewWriteFile(ws), tools.NewEditFile(ws),
			)
		},
		MaxRounds:     4,
		ContextBudget: 10000,
		WriteApproval: "workspace",
	}); err != nil {
		t.Fatalf("ConfigureRuntime: %v", err)
	}
	sess, err := a.CreateSessionOwned(ctx, "alice", dir, "p", "m", "自动写")
	if err != nil {
		t.Fatalf("CreateSessionOwned: %v", err)
	}
	task, err := a.SubmitTask(ctx, sess.ID, "写文件")
	if err != nil {
		t.Fatalf("SubmitTask: %v", err)
	}
	if done := waitTerminal(t, a, task.ID); done.Status != domain.TaskCompleted {
		t.Fatalf("终态 = %s（%s）", done.Status, done.Error)
	}
	records, err := a.ListAudit(ctx, 0, 100)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	auto, ok := findAudit(records, "write.auto")
	if !ok {
		t.Fatalf("缺少 write.auto 审计：%+v", records)
	}
	if auto.Actor != "policy" || auto.Principal != "" {
		t.Fatalf("write.auto actor/principal = %q/%q，期望 policy 且 principal 为空", auto.Actor, auto.Principal)
	}
}
