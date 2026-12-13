package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kennethfan/jiaoag/internal/domain"
)

// 每条回复前的元信息行：谁在答、什么模型、多久。正文不再重复 "jiaoag:"。
func TestTurnHeaderShowsModelAndStripsRolePrefix(t *testing.T) {
	m := newModel(t)
	m.fullscreen = true
	m.width, m.height = 120, 24
	m.sessionID = "ses_1"
	m.openTab("ses_1", "修登录超时", "agnes", "agnes-3.0-flash")
	m.sessionProvider, m.sessionModel = "agnes", "agnes-3.0-flash"
	m.turnModel = "agnes-3.0-flash"
	m.turnStartedAt = time.Now().Add(-12 * time.Second)
	m.appendLine("› 看一下 stats.go")
	m.appendLine("jiaoag: 我看了一下，问题在循环边界。")

	view := stripANSI(m.View().Content)
	if !strings.Contains(view, "jiaoag · agnes-3.0-flash · agnes · 12s") {
		t.Fatalf("缺少回合头：\n%s", view)
	}
	if strings.Contains(view, "jiaoag: 我看了一下") {
		t.Fatalf("正文不该再带 role 前缀：\n%s", view)
	}
	if !strings.Contains(view, "我看了一下，问题在循环边界。") {
		t.Fatalf("正文丢了：\n%s", view)
	}
}

// 围栏代码块：语言标签 + 偏暗底色，且内容不按行内 markdown 处理。
func TestCodeFenceRendersAsBlock(t *testing.T) {
	m := newModel(t)
	m.fullscreen = true
	m.width, m.height = 120, 24
	m.sessionID = "ses_1"
	m.appendLine("› 给个例子")
	m.appendLine("jiaoag: 这样写：")
	m.appendLine("```go")
	m.appendLine("if i < len(nums) { ** 不是斜体 ** }")
	m.appendLine("```")
	m.appendLine("jiaoag: 完事。")

	view := stripANSI(m.View().Content)
	if !strings.Contains(view, "go") {
		t.Fatalf("缺少代码块语言标签：\n%s", view)
	}
	if !strings.Contains(view, "if i < len(nums)") {
		t.Fatalf("代码内容丢了：\n%s", view)
	}
	// 代码里的 ** 必须原样保留：它不是 markdown 粗体。
	if !strings.Contains(view, "** 不是斜体 **") {
		t.Fatalf("代码块被当成 markdown 处理了：\n%s", view)
	}
}

// 列表：无序项保留 "- "，有序项保留序号——它们是结构，不能被吃掉。
func TestListItemsKeepTheirMarkers(t *testing.T) {
	m := newModel(t)
	m.fullscreen = true
	m.width, m.height = 120, 24
	m.sessionID = "ses_1"
	m.appendLine("jiaoag: 结论：")
	m.appendLine("- 第一点 **重要**")
	m.appendLine("1. 第一步 `go build`")

	view := stripANSI(m.View().Content)
	for _, want := range []string{"- 第一点 重要", "1. 第一步 go build"} {
		if !strings.Contains(view, want) {
			t.Fatalf("缺少 %q：\n%s", want, view)
		}
	}
}

// 终态摘要：有输出 token 与时长时给 tok/s，这是唯一有真实数据的速度。
func TestTaskSummaryShowsThroughput(t *testing.T) {
	m := newModel(t)
	m.taskStartedAt = time.Now().Add(-2 * time.Second)
	line := m.taskSummaryLine(domain.TaskStatusPayload{
		To:        domain.TaskCompleted,
		Round:     2,
		PromptTok: 1000,
		OutputTok: 400,
	})
	if !strings.Contains(line, "tok/s") {
		t.Fatalf("摘要缺少吞吐：%q", line)
	}
	if !strings.Contains(line, "2 轮") || !strings.Contains(line, "输入 1.0k / 输出 400") {
		t.Fatalf("摘要内容不对：%q", line)
	}
}

// 状态行的分支名直接读 .git/HEAD，fook 一个 git 不值。
func TestGitBranchReadsHead(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("ref: refs/heads/feat/tui\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := gitBranch(dir); got != "feat/tui" {
		t.Fatalf("分支 = %q", got)
	}

	// 分离头指针：给短 id。
	if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("0daffd1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := gitBranch(dir); got != "0daffd1a" {
		t.Fatalf("分离头指针 = %q", got)
	}

	// worktree：.git 是文件，指向真实的 gitdir。
	wt := t.TempDir()
	gitdir := filepath.Join(t.TempDir(), "wt-gitdir")
	if err := os.MkdirAll(gitdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitdir, "HEAD"), []byte("ref: refs/heads/wt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gitdir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := gitBranch(wt); got != "wt" {
		t.Fatalf("worktree 分支 = %q", got)
	}
	if got := gitBranch(""); got != "" {
		t.Fatalf("空工作区应返回空：%q", got)
	}
}
