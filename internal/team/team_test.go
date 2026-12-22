package team

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverEmptyDir(t *testing.T) {
	assets, err := Discover(t.TempDir())
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if !assets.Empty() {
		t.Fatalf("空目录不该有资产：%+v", assets)
	}
	if assets.Digest != "" {
		t.Fatalf("空目录 digest 应为空，实际 %q", assets.Digest)
	}
	if got, err := Discover(""); got != nil || err != nil {
		t.Fatalf("未配置应返回 nil,nil，实际 %+v %v", got, err)
	}
}

func TestDiscoverReadsPromptsSkillsMemory(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "prompts", "20-b.md"), "第二段\n")
	writeFile(t, filepath.Join(dir, "prompts", "10-a.md"), "第一段\n")
	writeFile(t, filepath.Join(dir, "prompts", "ignore.txt"), "不是 md")
	writeFile(t, filepath.Join(dir, "skills", "review", "SKILL.md"), "---\nname: review\n---\n正文")
	writeFile(t, filepath.Join(dir, "skills", "not-a-skill", "readme.md"), "没有 SKILL.md")
	writeFile(t, filepath.Join(dir, "memory.md"), "- 2026-12-20: 先跑 make check\n")

	assets, err := Discover(dir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(assets.Prompts) != 2 {
		t.Fatalf("提示数 = %d，期望 2：%+v", len(assets.Prompts), assets.Prompts)
	}
	if assets.Prompts[0].Path != "prompts/10-a.md" || assets.Prompts[1].Path != "prompts/20-b.md" {
		t.Fatalf("提示应按文件名排序：%+v", assets.PromptPaths())
	}
	if assets.Prompts[0].Text != "第一段" {
		t.Fatalf("提示正文应去掉首尾空白：%q", assets.Prompts[0].Text)
	}
	if len(assets.SkillDirs) != 1 || assets.SkillNames()[0] != "review" {
		t.Fatalf("技能目录 = %v，期望只有 review", assets.SkillNames())
	}
	if assets.Memory != "- 2026-12-20: 先跑 make check" {
		t.Fatalf("团队记忆 = %q", assets.Memory)
	}
	if assets.Digest == "" || len(assets.Digest) != 64 {
		t.Fatalf("digest = %q", assets.Digest)
	}
	if !strings.Contains(assets.Summary(), "提示 2 个") || !strings.Contains(assets.Summary(), "技能 1 个") ||
		!strings.Contains(assets.Summary(), "记忆 1 份") {
		t.Fatalf("Summary = %q", assets.Summary())
	}
}

func TestDigestChangesWithContent(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "prompts", "10-a.md"), "v1")
	first, err := Discover(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "prompts", "10-a.md"), "v2")
	second, err := Discover(dir)
	if err != nil {
		t.Fatal(err)
	}
	if first.Digest == second.Digest {
		t.Fatal("内容变了 digest 应变")
	}
}

func TestDiscoverMissingDirErrors(t *testing.T) {
	assets, err := Discover(filepath.Join(t.TempDir(), "nope"))
	if err == nil || assets != nil {
		t.Fatalf("不存在的目录应返回错误，实际 %+v %v", assets, err)
	}
}

func TestDiscoverTruncatesOversizedMemoryAndPrompts(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("团", 4000) // 12000 字节 > 8KB
	writeFile(t, filepath.Join(dir, "memory.md"), big)
	writeFile(t, filepath.Join(dir, "prompts", "10-big.md"), strings.Repeat("x", maxPromptFileBytes+100))
	assets, err := Discover(dir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if !strings.Contains(assets.Memory, "已截断") {
		t.Fatalf("超限的团队记忆应带截断提示：%q", assets.Memory[len(assets.Memory)-40:])
	}
	if len(assets.Memory) > maxMemoryBytes+200 {
		t.Fatalf("截断后的记忆仍过大：%d", len(assets.Memory))
	}
	if len(assets.Prompts) != 1 || !strings.Contains(assets.Prompts[0].Text, "已截断") {
		t.Fatalf("超限的提示片段应带截断提示：%+v", assets.Prompts)
	}
}
