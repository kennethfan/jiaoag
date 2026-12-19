package tools_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/tools"
)

func prepareTool(t *testing.T, tool tools.Tool, args map[string]any) (tools.Prepared, error) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("构造参数: %v", err)
	}
	return tool.Prepare(context.Background(), tools.Call{
		ID:   "call_1",
		Name: tool.Spec().Name,
		Args: raw,
	})
}

func mustChange(t *testing.T, tool tools.Tool, args map[string]any) *tools.Change {
	t.Helper()
	prepared, err := prepareTool(t, tool, args)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if prepared.Change == nil {
		t.Fatal("应产生变更提案")
	}
	return prepared.Change
}

// 工具层不该比审批层更严：临时目录本来就在「自动应用」的可写根里，
// 写工具却因为只接受相对路径把这条常规用法堵死了。
func TestWriteFileAcceptsAbsolutePathInsideTemp(t *testing.T) {
	ws, roots := rootsFixture(t)
	abs := filepath.Join(t.TempDir(), "proj", "main.go")

	change := mustChange(t, tools.NewWriteFileWithRoots(ws, roots),
		map[string]any{"path": abs, "content": "package main\n"})
	if change.Base == "" {
		t.Fatal("落在临时目录的写入应带 Base（落盘靠它定位）")
	}
	if !filepath.IsAbs(change.Path) {
		t.Fatalf("展示路径应为绝对路径，得到 %q", change.Path)
	}
	if change.Rel == "" || strings.HasPrefix(change.Rel, "..") {
		t.Fatalf("Rel 应是根内相对路径，得到 %q", change.Rel)
	}
}

func TestWriteFileAcceptsAbsolutePathInsideWorkspace(t *testing.T) {
	ws, roots := rootsFixture(t)
	// 父目录要先存在：Prepare 只算 diff，建目录发生在落盘那一步。
	if err := os.MkdirAll(filepath.Join(ws.Root(), "notes"), 0o755); err != nil {
		t.Fatalf("准备目录: %v", err)
	}
	abs := filepath.Join(ws.Root(), "notes", "a.md")

	change := mustChange(t, tools.NewWriteFileWithRoots(ws, roots),
		map[string]any{"path": abs, "content": "hello\n"})
	if change.Base != "" {
		t.Fatalf("主根内的写入不需要 Base，得到 %q", change.Base)
	}
	if change.Rel != filepath.Join("notes", "a.md") {
		t.Fatalf("Rel 应为主根内相对路径，得到 %q", change.Rel)
	}
	if change.Path != "notes/a.md" {
		t.Fatalf("展示路径应保持相对形式，得到 %q", change.Path)
	}
}

func TestWriteFileRejectsAbsolutePathOutsideWritable(t *testing.T) {
	ws, roots := rootsFixture(t)
	// 必须是当前平台认可的绝对路径：Windows 上 "/no-such-place/…" 没有盘符，
	// 会被当成工作区内的相对路径（这是合法行为），测不出「根外拒绝」。
	outside := "/no-such-place/outside/a.go"
	if runtime.GOOS == "windows" {
		outside = `C:\no-such-place\outside\a.go`
	}
	_, err := prepareTool(t, tools.NewWriteFileWithRoots(ws, roots),
		map[string]any{"path": outside, "content": "x\n"})
	if err == nil {
		t.Fatal("根外绝对路径应被拒")
	}
}

func TestEditFileAcceptsAbsolutePathInsideTemp(t *testing.T) {
	ws, roots := rootsFixture(t)
	abs := filepath.Join(t.TempDir(), "edit.go")
	if err := os.WriteFile(abs, []byte("old\n"), 0o644); err != nil {
		t.Fatalf("准备文件: %v", err)
	}

	change := mustChange(t, tools.NewEditFileWithRoots(ws, roots),
		map[string]any{"path": abs, "old_string": "old", "new_string": "new"})
	if change.Base == "" {
		t.Fatal("临时目录的编辑应带 Base")
	}
	if !strings.Contains(change.Diff, "-old") || !strings.Contains(change.Diff, "+new") {
		t.Fatalf("diff 不对:\n%s", change.Diff)
	}
}
