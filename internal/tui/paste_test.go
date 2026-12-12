package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestPasteAppendsToInput(t *testing.T) {
	m := newModel(t)
	m.input = "前缀 "

	next, cmd := m.Update(tea.PasteMsg{Content: "hello 世界"})
	if cmd != nil {
		t.Fatalf("粘贴不该触发命令: %v", cmd)
	}
	got := next.(*Model)
	if got.input != "前缀 hello 世界" {
		t.Fatalf("粘贴结果不对: %q", got.input)
	}
}

func TestPasteFlattensNewlinesAndTabs(t *testing.T) {
	m := newModel(t)
	next, _ := m.Update(tea.PasteMsg{Content: "第一行\r\n第二行\n第三行\t结尾"})
	got := next.(*Model)
	if strings.ContainsAny(got.input, "\r\n\t") {
		t.Fatalf("输入行不该含换行或制表符: %q", got.input)
	}
	if got.input != "第一行 第二行 第三行 结尾" {
		t.Fatalf("换行/制表符应换成空格: %q", got.input)
	}
}

func TestPasteIgnoredWhenModalOpen(t *testing.T) {
	m := newModel(t)
	m.help = true
	next, _ := m.Update(tea.PasteMsg{Content: "不该出现"})
	if got := next.(*Model); got.input != "" {
		t.Fatalf("面板打开时粘贴应被忽略，实际 %q", got.input)
	}
}

func TestPasteWorksWhileRenaming(t *testing.T) {
	m := newModel(t)
	m.renamingSession = "ses_1"
	next, _ := m.Update(tea.PasteMsg{Content: "新标题"})
	if got := next.(*Model); got.input != "新标题" {
		t.Fatalf("改名时粘贴应生效，实际 %q", got.input)
	}
}
