package app_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/app"
	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/event"
	"github.com/kennethfan/jiaoag/internal/llm"
	"github.com/kennethfan/jiaoag/internal/store"
	"github.com/kennethfan/jiaoag/internal/tools"
	"github.com/kennethfan/jiaoag/internal/workspace"
)

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func teamApp(t *testing.T, provider llm.Provider, skillDirs []string, teamDir, projectMode string) (*app.App, string) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(root, "jiaoag.db"))
	if err != nil {
		t.Fatalf("打开数据库: %v", err)
	}
	a := app.New(db, event.NewHub())
	t.Cleanup(func() { _ = a.Close() })
	wsDir := filepath.Join(root, "ws")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.ConfigureRuntime(app.RuntimeDeps{
		Provider: func(domain.Session) (llm.Provider, string, error) {
			return provider, "test-model", nil
		},
		Tools: func(ws *workspace.Workspace, _ tools.RuntimeEnv) (*tools.Registry, error) {
			return tools.NewRegistry(tools.NewReadFile(ws))
		},
		SkillDirs:     skillDirs,
		TeamDir:       teamDir,
		ProjectMode:   projectMode,
		MaxRounds:     3,
		ContextBudget: 10000,
	}); err != nil {
		t.Fatalf("ConfigureRuntime: %v", err)
	}
	return a, wsDir
}

func TestTeamAssetsInjectedIntoPromptAndSkills(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	teamDir := filepath.Join(root, "team")
	writeTestFile(t, filepath.Join(teamDir, "prompts", "10-style.md"), "TEAM-STYLE-RULE")
	writeTestFile(t, filepath.Join(teamDir, "memory.md"), "- 团队约定：先跑 make check")
	writeTestFile(t, filepath.Join(teamDir, "skills", "review", "SKILL.md"),
		"---\nname: review\ndescription: 团队审查流程\n---\n团队正文")
	writeTestFile(t, filepath.Join(teamDir, "skills", "team-only", "SKILL.md"),
		"---\nname: team-only\ndescription: 团队专属技能\n---\n团队正文")

	machineDir := filepath.Join(root, "machine-skills")
	writeTestFile(t, filepath.Join(machineDir, "review", "SKILL.md"),
		"---\nname: review\ndescription: 机器版审查\n---\n机器正文")

	provider := &captureProvider{}
	a, wsDir := teamApp(t, provider, []string{machineDir}, teamDir, "auto")

	// 项目级技能同名应覆盖团队与机器级。
	writeTestFile(t, filepath.Join(wsDir, ".jiaoag", "skills", "review", "SKILL.md"),
		"---\nname: review\ndescription: 项目版审查\n---\n项目正文")

	sess, err := a.CreateSession(ctx, wsDir, "", "", "团队资产")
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

	if !strings.Contains(sys, "TEAM-STYLE-RULE") {
		t.Fatal("团队提示没有进入系统提示")
	}
	if !strings.Contains(sys, "team:memory") && !strings.Contains(sys, "团队记忆") {
		t.Fatal("团队记忆没有进入系统提示")
	}
	if !strings.Contains(sys, "先跑 make check") {
		t.Fatal("团队记忆正文缺失")
	}
	// 技能索引：team-only（团队专属）在；review 的说明取项目版（后加载者胜）。
	if !strings.Contains(sys, "团队专属技能") {
		t.Fatalf("团队技能没有进技能索引：\n%s", sys)
	}
	if !strings.Contains(sys, "项目版审查") {
		t.Fatalf("项目级技能应覆盖同名团队技能：\n%s", sys)
	}
	if strings.Contains(sys, "团队审查流程") || strings.Contains(sys, "机器版审查") {
		t.Fatalf("被覆盖的旧描述不该出现：\n%s", sys)
	}
}

func TestTeamDirErrorDoesNotFailTask(t *testing.T) {
	ctx := context.Background()
	provider := &captureProvider{}
	a, wsDir := teamApp(t, provider, nil, filepath.Join(t.TempDir(), "missing-team"), "auto")
	sess, err := a.CreateSession(ctx, wsDir, "", "", "坏团队目录")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := a.SubmitTask(ctx, sess.ID, "打个招呼"); err != nil {
		t.Fatalf("SubmitTask: %v", err)
	}
	if done := waitTaskDone(t, a, sess.ID); done.Status != domain.TaskCompleted {
		t.Fatalf("团队目录不可读不该让任务失败：%s（%s）", done.Status, done.Error)
	}
}
