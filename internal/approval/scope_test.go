package approval

import (
	"strings"
	"testing"
)

func args(t *testing.T, raw string) []byte {
	t.Helper()
	return []byte(raw)
}

func TestScopeGroupsWritesByDirectory(t *testing.T) {
	key, label := Scope("write_file", args(t, `{"path":"notes/a.md","content":"x"}`))
	if key != ScopePrefix+"write|dir:notes" {
		t.Fatalf("写入键不对: %q", key)
	}
	if label != "目录 notes/" {
		t.Fatalf("写入标签不对: %q", label)
	}
	// 同目录不同文件得到同一个键：这就是「同类」。
	other, _ := Scope("write_file", args(t, `{"path":"notes/b.md"}`))
	if other != key {
		t.Fatalf("同目录应同键: %q vs %q", other, key)
	}
	// 另一个目录不共享。
	sub, _ := Scope("write_file", args(t, `{"path":"notes/sub/c.md"}`))
	if sub == key {
		t.Fatal("子目录不该与父目录同键")
	}
}

func TestScopeRootDirectory(t *testing.T) {
	key, label := Scope("edit_file", args(t, `{"path":"main.go"}`))
	if key != ScopePrefix+"write|dir:" {
		t.Fatalf("根目录键不对: %q", key)
	}
	if label != "目录 工作区根" {
		t.Fatalf("根目录标签不对: %q", label)
	}
}

func TestScopeSkipsSensitivePaths(t *testing.T) {
	for _, path := range []string{".env", "notes/.env.local", "AGENTS.md", "deploy/id_rsa", "x/.github/workflows/ci.yml", "sub/.jiaoag/mcp.yaml"} {
		key, label := Scope("write_file", args(t, `{"path":"`+path+`"}`))
		if key != "" || label != "" {
			t.Errorf("敏感路径 %s 不该参与放宽: %q %q", path, key, label)
		}
	}
}

func TestScopeHandlesAdditionalRootAlias(t *testing.T) {
	key, _ := Scope("write_file", args(t, `{"path":"lib:notes/a.md"}`))
	if key != ScopePrefix+"write|dir:lib:notes" {
		t.Fatalf("附加根键不对: %q", key)
	}
	if k, _ := Scope("write_file", args(t, `{"path":"lib:.env"}`)); k != "" {
		t.Fatalf("附加根里的敏感路径也不该放宽: %q", k)
	}
}

func TestScopeCommandUsesProgramAndSubcommand(t *testing.T) {
	key, label := Scope("run_command", args(t, `{"argv":["go","build","./..."]}`))
	if key != ScopePrefix+"cmd|go build" || label != "命令 go build" {
		t.Fatalf("命令键/标签不对: %q %q", key, label)
	}
	// 同一子命令、不同目标共享。
	other, _ := Scope("run_command", args(t, `{"argv":["go","build","./internal/..."]}`))
	if other != key {
		t.Fatalf("同子命令应同键: %q vs %q", other, key)
	}
	// 不同子命令不共享。
	test, _ := Scope("run_command", args(t, `{"argv":["go","test","./..."]}`))
	if test == key {
		t.Fatal("go test 不该共享 go build 的放行")
	}
}

func TestScopeCommandRefusesBroadShapes(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"shell 原文", `{"shell":"ls | head -3"}`},
		{"sh -c", `{"argv":["sh","-c","ls"]}`},
		{"python -c", `{"argv":["python3","-c","print(1)"]}`},
		{"没有子命令", `{"argv":["curl","https://example.com"]}`},
		{"只有 flag", `{"argv":["go","-C","elsewhere","build"]}`},
		{"发布类子命令", `{"argv":["npm","publish"]}`},
		{"部署类子命令", `{"argv":["mvn","deploy"]}`},
		{"安装目标", `{"argv":["make","install"]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if key, _ := Scope("run_command", args(t, tc.raw)); key != "" {
				t.Fatalf("不该放宽: %q", key)
			}
		})
	}
}

func TestScopeKeepsScriptNameForNpmRun(t *testing.T) {
	key, label := Scope("run_command", args(t, `{"argv":["npm","run","build"]}`))
	if key != ScopePrefix+"cmd|npm run build" || label != "命令 npm run build" {
		t.Fatalf("npm run 应带上脚本名: %q %q", key, label)
	}
	other, _ := Scope("run_command", args(t, `{"argv":["npm","run","deploy"]}`))
	if other == key {
		t.Fatal("npm run deploy 不该共享 npm run build 的放行")
	}
}

func TestScopeExternalToolsByToolName(t *testing.T) {
	key, label := Scope("mcp__fs__read_text_file", args(t, `{"path":"a.txt"}`))
	if key != ScopePrefix+"tool|mcp__fs__read_text_file" {
		t.Fatalf("外部工具键不对: %q", key)
	}
	if label != "工具 mcp__fs__read_text_file" {
		t.Fatalf("外部工具标签不对: %q", label)
	}
	other, _ := Scope("mcp__fs__read_text_file", args(t, `{"path":"b.txt"}`))
	if other != key {
		t.Fatal("同一外部工具的不同参数应共享")
	}
	if k, _ := Scope("mcp__fs__write_file", args(t, `{}`)); k == key {
		t.Fatal("不同外部工具不该共享")
	}
}

func TestScopeUnknownToolIsExactOnly(t *testing.T) {
	for _, tool := range []string{"read_file", "grep", "glob", "remember", "skill", "read_output", "git_status", "job"} {
		if key, _ := Scope(tool, args(t, `{"path":"a"}`)); key != "" {
			t.Errorf("%s 不该有放宽键: %q", tool, key)
		}
	}
}

func TestDescribeSummarisesCall(t *testing.T) {
	cases := map[string]string{
		"write_file":  `{"path":"notes/a.md"}`,
		"run_command": `{"argv":["go","build","./..."]}`,
	}
	want := map[string]string{
		"write_file":  "write_file notes/a.md",
		"run_command": "run_command go build ./...",
	}
	for tool, raw := range cases {
		if got := Describe(tool, args(t, raw)); got != want[tool] {
			t.Errorf("%s 描述应为 %q，实际 %q", tool, want[tool], got)
		}
	}
	if got := Describe("mcp__x__y", args(t, `{"path":"a"}`)); !strings.Contains(got, "mcp__x__y") {
		t.Fatalf("外部工具描述应含工具名: %q", got)
	}
}
