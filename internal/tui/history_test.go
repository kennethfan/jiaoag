package tui

import (
	tea "charm.land/bubbletea/v2"
	"fmt"
	"strings"
	"testing"
)

func TestHistoryAddSkipsConsecutiveDuplicates(t *testing.T) {
	var h historyState
	h.add("第一条")
	h.add("第一条")
	h.add("  第二条  ")
	if len(h.entries) != 2 {
		t.Fatalf("连续重复应只记一次，实际 %v", h.entries)
	}
	if h.entries[1] != "第二条" {
		t.Errorf("提交内容应去首尾空白，得到 %q", h.entries[1])
	}
	h.add("")
	if len(h.entries) != 2 {
		t.Errorf("空输入不该进历史，实际 %v", h.entries)
	}
}

func TestHistoryPrevKeepsDraftAndNextRestoresIt(t *testing.T) {
	var h historyState
	h.add("older")
	h.add("newer")

	got, ok := h.prev("草稿")
	if !ok || got != "newer" {
		t.Fatalf("第一次 ↑ 应拿到最新一条，得到 %q ok=%v", got, ok)
	}
	if got, _ := h.prev(got); got != "older" {
		t.Fatalf("第二次 ↑ 应再往前一条，得到 %q", got)
	}
	// 已经在最旧一条，继续 ↑ 保持不变。
	if got, _ := h.prev(got); got != "older" {
		t.Errorf("越过最旧一条应停住，得到 %q", got)
	}
	if got, _ := h.next(); got != "newer" {
		t.Fatalf("↓ 应回到更新的一条，得到 %q", got)
	}
	if got, _ := h.next(); got != "草稿" {
		t.Fatalf("越过最新一条应还回草稿，得到 %q", got)
	}
	if _, ok := h.next(); ok {
		t.Error("退出翻阅后 ↓ 不该再有内容")
	}
}

func TestHistoryLimitDropsOldest(t *testing.T) {
	var h historyState
	for i := 0; i < historyLimit+5; i++ {
		h.add(fmt.Sprintf("entry-%03d", i))
	}
	if len(h.entries) != historyLimit {
		t.Fatalf("超过上限应截断到 %d，实际 %d", historyLimit, len(h.entries))
	}
	if h.entries[0] != "entry-005" {
		t.Errorf("应丢掉最旧的几条，首条是 %q", h.entries[0])
	}
}

func TestInputHistoryBrowsesSubmittedPrompts(t *testing.T) {
	m := newModel(t)
	m.taskStatus = ""
	typeText(t, m, "第一个任务")
	m.Update(keyMsg("enter"))
	typeText(t, m, "第二个任务")
	m.Update(keyMsg("enter"))

	typeText(t, m, "半句草稿")
	m.Update(keyMsg("up"))
	if m.input != "第二个任务" {
		t.Fatalf("↑ 应取到最近一次提交，得到 %q", m.input)
	}
	m.Update(keyMsg("up"))
	if m.input != "第一个任务" {
		t.Fatalf("再 ↑ 应取到更早一条，得到 %q", m.input)
	}
	m.Update(keyMsg("down"))
	m.Update(keyMsg("down"))
	if m.input != "半句草稿" {
		t.Fatalf("↓ 回到底部应恢复草稿，得到 %q", m.input)
	}
}

func TestTypingResetsHistoryBrowsing(t *testing.T) {
	m := newModel(t)
	m.taskStatus = ""
	typeText(t, m, "历史任务")
	m.Update(keyMsg("enter"))

	m.Update(keyMsg("up"))
	if m.input != "历史任务" {
		t.Fatalf("↑ 应取到历史，得到 %q", m.input)
	}
	typeText(t, m, "X")
	if m.input != "历史任务X" {
		t.Fatalf("在历史条目后继续输入应接在后面，得到 %q", m.input)
	}
	// 退出翻阅后再 ↓ 不该把刚改的内容换成草稿。
	m.Update(keyMsg("down"))
	if m.input != "历史任务X" {
		t.Errorf("退出翻阅后 ↓ 应无动作，得到 %q", m.input)
	}
}

func TestHistoryDoesNotRecordSlashCommands(t *testing.T) {
	m := newModel(t)
	typeText(t, m, "/models")
	m.Update(keyMsg("enter"))
	for _, e := range m.history.entries {
		if strings.HasPrefix(e, "/") {
			t.Errorf("斜杠命令不该进输入历史，得到 %q", e)
		}
	}
}

// 终端把大写字母报成 shift+a（Code='a'、Text="A"、Mod=ModShift），
// Keystroke() 于是是 "shift+A"。早先按 rune 计数插入字符的写法会把它丢掉。
func TestUppercaseKeysAreTyped(t *testing.T) {
	m := newModel(t)
	m.Update(tea.KeyPressMsg{Code: 'a', Text: "A", Mod: tea.ModShift})
	m.Update(tea.KeyPressMsg{Code: 'b', Text: "b"})
	if m.input != "Ab" {
		t.Fatalf("大写字母应能输入，得到 %q", m.input)
	}
	// ctrl 组合仍然不能当文本插入。
	m.Update(tea.KeyPressMsg{Code: 'a', Text: "a", Mod: tea.ModCtrl})
	if m.input != "Ab" {
		t.Errorf("ctrl+a 不该写入文本，得到 %q", m.input)
	}
}
