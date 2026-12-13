package tui

import (
	"strings"
	"testing"
)

func TestBlockKindPrefixes(t *testing.T) {
	cases := map[string]string{
		"› 看下这个":            "prompt",
		"jiaoag: 好的":        "assistant",
		"⚙ read_file a.txt": "tool",
		"── 第 2 轮 ──":       "meta",
		"  │ 继续的输出":         "",
		"  续行":              "",
	}
	for line, want := range cases {
		if got := blockKind(line); got != want {
			t.Errorf("blockKind(%q) = %q，期望 %q", line, got, want)
		}
	}
}

// 底色必须铺满整行，否则右侧会露出参差的锯齿块。
func TestShadePadsToFullWidth(t *testing.T) {
	s := styler{enabled: true}
	out := s.shade("abc", true, 10)
	if !strings.HasPrefix(out, zebraBG) {
		t.Fatalf("缺少底色前缀: %q", out)
	}
	if got := displayWidth(out); got != 10 {
		t.Fatalf("底色应铺满 10 列，实际 %d: %q", got, out)
	}
	if !strings.HasSuffix(out, "\x1b[0m") {
		t.Fatalf("应以 reset 收尾: %q", out)
	}
}

func TestShadeDisabledLeavesLineAlone(t *testing.T) {
	off := styler{enabled: false}
	if got := off.shade("abc", true, 10); got != "abc" {
		t.Fatalf("关闭时不该改动内容: %q", got)
	}
	on := styler{enabled: true}
	if got := on.shade("abc", false, 10); got != "abc" {
		t.Fatalf("未选中时不该加底色: %q", got)
	}
}

func TestNoColorDisablesShading(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	if newStyler().enabled {
		t.Fatal("NO_COLOR 下应关闭样式（含斑马纹）")
	}
}

// 对话按块交替：有底色与无底色的行都应出现，且不是整屏一种颜色。
func TestDialogBlocksAlternate(t *testing.T) {
	m := newModel(t)
	m.dialog = []string{
		"› 第一个问题",
		"",
		"jiaoag: 第一个回答",
		"",
		"› 第二个问题",
		"",
		"jiaoag: 第二个回答",
	}

	view := m.View().Content
	if !strings.Contains(view, zebraBG) {
		t.Fatal("对话里应出现斑马底色")
	}
	shaded, plain := 0, 0
	for _, line := range strings.Split(view, "\n") {
		if line == "" {
			continue
		}
		if strings.Contains(line, zebraBG) {
			shaded++
		} else {
			plain++
		}
	}
	if shaded == 0 || plain == 0 {
		t.Fatalf("应同时存在有底色与无底色的行: shaded=%d plain=%d", shaded, plain)
	}
}

// 块与块之间留一行空白：斑马底色连着时会读成一个大块。
func TestDialogBlocksGetBlankLineBetween(t *testing.T) {
	m := newModel(t)
	m.dialog = []string{"› 问题", "jiaoag: 回答"}
	rows := strings.Split(m.View().Content, "\n")
	blank := 0
	for _, row := range rows {
		if strings.TrimSpace(stripANSI(row)) == "" {
			blank++
		}
	}
	if blank == 0 {
		t.Fatalf("两块之间应有空行\n%s", strings.Join(rows, "\n"))
	}
}
