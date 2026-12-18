//go:build unix

package tools_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	execpkg "github.com/kennethfan/jiaoag/internal/exec"
	"github.com/kennethfan/jiaoag/internal/tools"
	"github.com/kennethfan/jiaoag/internal/workspace"
)

func TestRunCommandCwdSelectsDirectory(t *testing.T) {
	b := &fakeBackend{result: execpkgResultOK()}
	reg, dir := commandRegistry(t, b, false)
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	res, p, err := reg.Run(context.Background(), call("run_command", `{"argv":["go","run","."],"cwd":"sub"}`))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.IsError {
		t.Fatalf("不该失败: %s", res.Content)
	}
	if got := p.Command.Cwd; got != realPath(t, sub) {
		t.Fatalf("cwd 应为 %s，实际 %s", realPath(t, sub), got)
	}
}

func TestRunCommandCwdAcceptsAbsolutePath(t *testing.T) {
	b := &fakeBackend{result: execpkgResultOK()}
	reg, _ := commandRegistry(t, b, false)
	abs := t.TempDir()

	if _, p, err := reg.Run(context.Background(), call("run_command",
		`{"argv":["go","run","."],"cwd":"`+abs+`"}`)); err != nil {
		t.Fatalf("Run: %v", err)
	} else if p.Command.Cwd != realPath(t, abs) {
		t.Fatalf("cwd 应为 %s，实际 %s", realPath(t, abs), p.Command.Cwd)
	}
}

func TestRunCommandCwdRejectsBadPaths(t *testing.T) {
	b := &fakeBackend{result: execpkgResultOK()}
	reg, dir := commandRegistry(t, b, false)
	file := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		args   string
		expect string
	}{
		{`{"argv":["go","build"],"cwd":"nope"}`, "cwd 不存在"},
		{`{"argv":["go","build"],"cwd":"a.txt"}`, "cwd 不是目录"},
	}
	for _, tc := range cases {
		res, _, err := reg.Run(context.Background(), call("run_command", tc.args))
		if err != nil {
			t.Fatalf("Run 不该返回 error（应转成工具失败）: %v", err)
		}
		if !res.IsError || !strings.Contains(res.Content, tc.expect) {
			t.Errorf("args=%s 应报 %q，实际 %q（isError=%v）", tc.args, tc.expect, res.Content, res.IsError)
		}
	}
}

func TestRunCommandCwdUsesAliasRoot(t *testing.T) {
	b := &fakeBackend{result: execpkgResultOK()}
	dir := t.TempDir()
	ws, err := workspace.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	lib := t.TempDir()
	roots, err := workspace.NewRoots(ws, []workspace.NamedRoot{{Alias: "lib", Path: lib}})
	if err != nil {
		t.Fatal(err)
	}
	env := commandEnvFor(dir, b)
	env.Roots = roots
	tool := tools.NewRunCommand(ws, env)

	p, err := tool.Prepare(context.Background(), call("run_command",
		`{"argv":["go","run","."],"root":"lib","cwd":"."}`))
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if p.Command.Cwd != realPath(t, lib) {
		t.Fatalf("相对 cwd 应按别名根解析，实际 %s", p.Command.Cwd)
	}
	if p.Command.Root != "lib" {
		t.Fatalf("root 应保留: %q", p.Command.Root)
	}
}

func TestRunCommandSchemaMentionsCwd(t *testing.T) {
	b := &fakeBackend{}
	reg, _ := commandRegistry(t, b, false)
	for _, spec := range reg.Specs() {
		if spec.Name != "run_command" && spec.Name != "check_command" {
			continue
		}
		if !strings.Contains(string(spec.Schema), `"cwd"`) {
			t.Fatalf("%s 的 schema 缺少 cwd", spec.Name)
		}
		if !strings.Contains(spec.Description, "cwd") {
			t.Fatalf("%s 的描述应提到 cwd", spec.Name)
		}
	}
}

// realPath 解析符号链接：macOS 上 /var 与 /private/var 是同一目录。
func realPath(t *testing.T, p string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatalf("EvalSymlinks(%s): %v", p, err)
	}
	return real
}

// execpkgResultOK 是成功结果的简写，避免每个用例重复字段。
func execpkgResultOK() execpkg.Result {
	return execpkg.Result{ExitCode: 0, Output: "ok\n"}
}
