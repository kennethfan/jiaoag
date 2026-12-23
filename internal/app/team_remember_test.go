package app_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/app"
	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/event"
	"github.com/kennethfan/jiaoag/internal/llm"
	"github.com/kennethfan/jiaoag/internal/store"
	"github.com/kennethfan/jiaoag/internal/team"
	"github.com/kennethfan/jiaoag/internal/tools"
	"github.com/kennethfan/jiaoag/internal/workspace"
)

// teamRememberApp 建一个带团队记忆工具的运行环境，teamDir 为空表示走项目内兜底。
func teamRememberApp(t *testing.T, provider llm.Provider, teamDir, writeApproval string) *app.App {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "jiaoag.db"))
	if err != nil {
		t.Fatalf("打开数据库: %v", err)
	}
	a := app.New(db, event.NewHub())
	t.Cleanup(func() { _ = a.Close() })
	if err := a.ConfigureRuntime(app.RuntimeDeps{
		Provider: func(domain.Session) (llm.Provider, string, error) {
			return provider, "test-model", nil
		},
		Tools: func(ws *workspace.Workspace, _ tools.RuntimeEnv) (*tools.Registry, error) {
			return tools.NewRegistry(tools.NewReadFile(ws), tools.NewRememberWithTeam(ws, teamDir))
		},
		TeamDir:       teamDir,
		WriteApproval: writeApproval,
		MaxRounds:     4,
		ContextBudget: 10000,
	}); err != nil {
		t.Fatalf("ConfigureRuntime: %v", err)
	}
	return a
}

func rememberToolRound(args string) func(func(llm.Chunk) error) error {
	return func(fn func(llm.Chunk) error) error {
		if err := fn(llm.Chunk{ToolCallDelta: &llm.ToolCallDelta{Index: 0, ID: "call_r", Name: "remember"}}); err != nil {
			return err
		}
		if err := fn(llm.Chunk{ToolCallDelta: &llm.ToolCallDelta{Index: 0, ArgsFragment: args}}); err != nil {
			return err
		}
		return fn(llm.Chunk{Done: true, StopReason: llm.StopToolUse})
	}
}

func TestTeamRememberWritesTeamDirAndAudit(t *testing.T) {
	ctx := context.Background()
	teamDir := filepath.Join(t.TempDir(), "team")
	if err := os.MkdirAll(teamDir, 0o755); err != nil {
		t.Fatal(err)
	}
	a := teamRememberApp(t, &captureProvider{}, teamDir, "")
	wsDir := t.TempDir()
	sess, err := a.CreateSession(ctx, wsDir, "", "", "团队记忆")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	path, entry, err := a.TeamRemember(ctx, sess.ID, "  先跑\tmake check ", "alice")
	if err != nil {
		t.Fatalf("TeamRemember: %v", err)
	}
	if path != "team.dir/memory.md" {
		t.Fatalf("落点 = %q，期望 team.dir/memory.md", path)
	}
	if !regexp.MustCompile(`^- \d{4}-\d{2}-\d{2}: 先跑 make check$`).MatchString(entry) {
		t.Fatalf("条目格式不对：%q", entry)
	}
	got, err := os.ReadFile(filepath.Join(teamDir, "memory.md"))
	if err != nil {
		t.Fatalf("读取团队记忆: %v", err)
	}
	if string(got) != entry+"\n" {
		t.Fatalf("文件内容 = %q，期望 %q", got, entry+"\n")
	}

	// 第二次追加保留旧条目。
	_, second, err := a.TeamRemember(ctx, sess.ID, "第二条", "alice")
	if err != nil {
		t.Fatalf("第二次 TeamRemember: %v", err)
	}
	got, err = os.ReadFile(filepath.Join(teamDir, "memory.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), entry) || !strings.Contains(string(got), second) {
		t.Fatalf("追加后旧条目丢了：%q", got)
	}

	// 重复与空内容拒绝。
	if _, _, err := a.TeamRemember(ctx, sess.ID, "先跑 make check", "alice"); err == nil || !strings.Contains(err.Error(), "已经") {
		t.Fatalf("重复内容应被拒绝，实际 %v", err)
	}
	if _, _, err := a.TeamRemember(ctx, sess.ID, "   ", "alice"); err == nil {
		t.Fatal("空内容应被拒绝")
	}

	// 审计：动作、操作人、principal 与 detail 都齐全。
	records, err := a.ListAudit(ctx, 0, 100)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	var found *domain.AuditRecord
	for i := range records {
		if records[i].Action == "team.memory.remember" {
			found = &records[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("没有 team.memory.remember 审计：%+v", records)
	}
	if found.Actor != "user" || found.Principal != "alice" {
		t.Fatalf("审计 actor/principal = %q/%q", found.Actor, found.Principal)
	}
	var detail team.MemoryAuditDetail
	if err := json.Unmarshal(found.Detail, &detail); err != nil {
		t.Fatalf("解码审计 detail: %v (%s)", err, found.Detail)
	}
	if detail.SessionID != string(sess.ID) || detail.Path != "team.dir/memory.md" ||
		detail.Entry != entry || detail.User != "alice" {
		t.Fatalf("审计 detail = %+v", detail)
	}
}

func TestTeamRememberFallsBackToProjectFile(t *testing.T) {
	ctx := context.Background()
	a := teamRememberApp(t, &captureProvider{}, "", "")
	wsDir := t.TempDir()
	sess, err := a.CreateSession(ctx, wsDir, "", "", "兜底团队记忆")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	path, entry, err := a.TeamRemember(ctx, sess.ID, "工作区团队记忆", "bob")
	if err != nil {
		t.Fatalf("TeamRemember: %v", err)
	}
	if path != team.ProjectMemoryRel {
		t.Fatalf("落点 = %q，期望 %q", path, team.ProjectMemoryRel)
	}
	got, err := os.ReadFile(filepath.Join(wsDir, team.ProjectMemoryRel))
	if err != nil {
		t.Fatalf("读取兜底文件: %v", err)
	}
	if !strings.Contains(string(got), entry) {
		t.Fatalf("兜底文件内容 = %q，缺条目 %q", got, entry)
	}
}

// 未配置 team.dir 时，项目内兜底的团队记忆要进 team:memory 层。
func TestProjectTeamMemoryInjectedWhenNoTeamDir(t *testing.T) {
	provider := &captureProvider{}
	a, wsDir := teamApp(t, provider, nil, "", "auto")
	writeTestFile(t, filepath.Join(wsDir, team.ProjectMemoryRel), "- 2026-01-01: 工作区团队约定")

	ctx := context.Background()
	sess, err := a.CreateSession(ctx, wsDir, "", "", "团队记忆注入")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := a.SubmitTask(ctx, sess.ID, "打个招呼"); err != nil {
		t.Fatalf("SubmitTask: %v", err)
	}
	if done := waitTaskDone(t, a, sess.ID); done.Status != domain.TaskCompleted {
		t.Fatalf("任务终态 = %s（%s）", done.Status, done.Error)
	}
	if len(provider.systems) == 0 {
		t.Fatal("provider 没有收到请求")
	}
	sys := provider.systems[0]
	if !strings.Contains(sys, "## 团队记忆") || !strings.Contains(sys, "工作区团队约定") {
		t.Fatalf("项目内团队记忆没有注入团队记忆层：\n%s", sys)
	}
}

// 配了 team.dir 就只认 team.dir/memory.md，不叠加项目内兜底文件。
func TestTeamDirMemoryWinsOverProjectFallback(t *testing.T) {
	provider := &captureProvider{}
	teamDir := filepath.Join(t.TempDir(), "team")
	writeTestFile(t, filepath.Join(teamDir, "memory.md"), "- 2026-01-01: 团队目录记忆")
	a, wsDir := teamApp(t, provider, nil, teamDir, "auto")
	writeTestFile(t, filepath.Join(wsDir, team.ProjectMemoryRel), "- 2026-01-01: 工作区团队记忆")

	ctx := context.Background()
	sess, err := a.CreateSession(ctx, wsDir, "", "", "团队目录优先")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := a.SubmitTask(ctx, sess.ID, "打个招呼"); err != nil {
		t.Fatalf("SubmitTask: %v", err)
	}
	if done := waitTaskDone(t, a, sess.ID); done.Status != domain.TaskCompleted {
		t.Fatalf("任务终态 = %s（%s）", done.Status, done.Error)
	}
	sys := provider.systems[0]
	if !strings.Contains(sys, "团队目录记忆") {
		t.Fatalf("team.dir 记忆缺失：\n%s", sys)
	}
	if strings.Contains(sys, "工作区团队记忆") {
		t.Fatalf("配了 team.dir 不该再叠加兜底文件：\n%s", sys)
	}
}

// remember target:team 即使在 write_approval=off、team.dir 位于临时目录时也必须审批。
func TestRememberTeamToolRequiresApprovalEvenWhenOff(t *testing.T) {
	ctx := context.Background()
	teamDir := filepath.Join(t.TempDir(), "team")
	if err := os.MkdirAll(teamDir, 0o755); err != nil {
		t.Fatal(err)
	}
	provider := &roundProvider{rounds: []func(func(llm.Chunk) error) error{
		rememberToolRound(`{"text":"团队事实","target":"team"}`),
		textRound("记下了"),
	}}
	a := teamRememberApp(t, provider, teamDir, "off")
	sess, err := a.CreateSessionOwned(ctx, "alice", t.TempDir(), "p", "m", "团队记忆审批")
	if err != nil {
		t.Fatalf("CreateSessionOwned: %v", err)
	}
	task, err := a.SubmitTask(ctx, sess.ID, "记一条团队记忆")
	if err != nil {
		t.Fatalf("SubmitTask: %v", err)
	}

	approvalID := waitApproval(t, a, sess.ID)
	if _, err := os.Stat(filepath.Join(teamDir, "memory.md")); !os.IsNotExist(err) {
		t.Fatalf("审批前不该落盘：%v", err)
	}
	if err := a.ResolveApprovalBy(ctx, sess.ID, approvalID, domain.DecisionAllowOnce, "", "alice"); err != nil {
		t.Fatalf("ResolveApprovalBy: %v", err)
	}
	done := waitTerminal(t, a, task.ID)
	if done.Status != domain.TaskCompleted {
		t.Fatalf("终态 = %s（%s）", done.Status, done.Error)
	}
	got, err := os.ReadFile(filepath.Join(teamDir, "memory.md"))
	if err != nil {
		t.Fatalf("读取团队记忆: %v", err)
	}
	if !strings.Contains(string(got), "团队事实") {
		t.Fatalf("批准后应写入团队记忆：%q", got)
	}

	records, err := a.ListAudit(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var applied *domain.AuditRecord
	for i := range records {
		if records[i].Action == "write.applied" {
			applied = &records[i]
			break
		}
	}
	if applied == nil {
		t.Fatalf("缺少 write.applied 审计：%+v", records)
	}
	if applied.Principal != "alice" {
		t.Fatalf("write.applied principal = %q，期望 alice", applied.Principal)
	}
}
