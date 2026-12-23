package team

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMemoryLocation(t *testing.T) {
	teamDir := filepath.Join(t.TempDir(), "team")
	wsRoot := t.TempDir()

	shared := MemoryLocation(teamDir, wsRoot)
	if !shared.Shared || shared.Dir != teamDir || shared.Rel != "memory.md" || shared.Display != "team.dir/memory.md" {
		t.Fatalf("配了 team.dir 的落点 = %+v", shared)
	}

	project := MemoryLocation("", wsRoot)
	if project.Shared || project.Dir != wsRoot || project.Rel != ".jiaoag/memory/team.md" || project.Display != ".jiaoag/memory/team.md" {
		t.Fatalf("未配置 team.dir 的兜底落点 = %+v", project)
	}
}

func TestAppendMemoryFirstAndExisting(t *testing.T) {
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	entry, content, err := AppendMemory(nil, false, "  先跑\tmake check ", at)
	if err != nil {
		t.Fatalf("AppendMemory: %v", err)
	}
	if entry != "- 2026-12-21: 先跑 make check" {
		t.Fatalf("entry = %q", entry)
	}
	if string(content) != entry+"\n" {
		t.Fatalf("首次追加内容 = %q", content)
	}

	old := []byte("- 2026-12-20: 旧条目\r\n")
	entry2, content2, err := AppendMemory(old, true, "新条目", at)
	if err != nil {
		t.Fatalf("AppendMemory 追加: %v", err)
	}
	if entry2 != "- 2026-12-21: 新条目" {
		t.Fatalf("entry2 = %q", entry2)
	}
	want := "- 2026-12-20: 旧条目\r\n- 2026-12-21: 新条目\r\n"
	if string(content2) != want {
		t.Fatalf("保留旧内容与换行风格：%q，期望 %q", content2, want)
	}
}

func TestAppendMemoryRejectsBadInput(t *testing.T) {
	at := time.Now()
	cases := map[string]struct {
		old    []byte
		exists bool
		text   string
		want   string
	}{
		"空":   {text: "  ", want: "不能为空"},
		"超长":  {text: strings.Repeat("字", 501), want: "最多 500 字"},
		"重复":  {old: []byte("- 2026-01-01: 已知事实\n"), exists: true, text: "已知事实", want: "已经有一条"},
		"超总量": {old: []byte(strings.Repeat("x", 8<<10-10) + "\n"), exists: true, text: "再来一条", want: "上限"},
	}
	for name, tc := range cases {
		if _, _, err := AppendMemory(tc.old, tc.exists, tc.text, at); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s 应被拒绝并提示 %q，实际 %v", name, tc.want, err)
		}
	}
}

func TestReadMemoryMissingEmptyAndTruncated(t *testing.T) {
	dir := t.TempDir()
	if _, exists, err := ReadMemory(dir, ProjectMemoryRel); err != nil || exists {
		t.Fatalf("不存在应返回 exists=false：%v %v", exists, err)
	}

	path := filepath.Join(dir, ProjectMemoryRel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("  \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, exists, err := ReadMemory(dir, ProjectMemoryRel); err != nil || exists {
		t.Fatalf("空白文件应视为不存在：%v %v", exists, err)
	}

	big := strings.Repeat("团", 4000) // 12000 字节 > 8KB
	if err := os.WriteFile(path, []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	text, exists, err := ReadMemory(dir, ProjectMemoryRel)
	if err != nil || !exists {
		t.Fatalf("读取超限记忆：%v %v", exists, err)
	}
	if !strings.Contains(text, "已截断") || len(text) > maxMemoryBytes+200 {
		t.Fatalf("应截断并附提示，长度 %d：%q", len(text), text[max(0, len(text)-40):])
	}
}
