package tui

import (
	"strings"
	"testing"
)

// 9 个面板走同一套外观：标题强调、分隔线 ASCII 且压暗、底栏压暗、整块在
// 左栏里居中。内容各写各的，但这四件事必须一致，否则每开一个面板都像换了
// 一个应用。
func TestPanelsShareOneSkeleton(t *testing.T) {
	m := newModel(t)
	m.fullscreen = true
	m.width, m.height = 120, 32
	m.sessionID = "ses_1"

	cases := []struct {
		name string
		open func()
	}{
		{"帮助", func() { m.help = true }},
		{"队列", func() { m.queuePanel = &queuePanelView{} }},
		{"状态", func() { m.statusPanel = newStatusPanel(sampleRuntimeInfo()) }},
		{"模型", func() { m.modelPanel = newModelPanel([]string{"a-model", "b-model"}, "a-model", "config") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m.help, m.queuePanel, m.statusPanel, m.modelPanel = false, nil, nil, nil
			c.open()
			view := m.View().Content
			lines := strings.Split(strings.TrimRight(view, "\n"), "\n")
			if len(lines) != 32 {
				t.Fatalf("帧高应为 32，实际 %d", len(lines))
			}
			l := newLayout(m.width, m.height, m.inputVisualRows(m.width), 0)
			margin := (l.Left - panelWidth) / 2
			if margin <= 0 {
				t.Fatalf("120 列时面板应居中，margin=%d", margin)
			}
			// 面板区从标签栏之后开始，找到第一行带缩进（margin 个空格）的行。
			foundTitle := false
			foundRule := false
			for _, line := range lines[1 : len(lines)-4] {
				plain := stripANSI(line)
				if !strings.HasPrefix(plain, strings.Repeat(" ", margin)) {
					continue
				}
				body := plain[margin:]
				if !foundTitle && strings.TrimSpace(body) != "" {
					if line == plain {
						t.Fatalf("标题行应带颜色：%q", plain)
					}
					foundTitle = true
					continue
				}
				if strings.Trim(body, "- ") == "" && len([]rune(strings.TrimSpace(body))) >= 8 {
					foundRule = true
					if strings.Contains(body, "─") {
						t.Fatalf("分隔线仍是 ambiguous width 字符：%q", body)
					}
				}
			}
			if !foundTitle || !foundRule {
				t.Fatalf("面板缺少标题或 ASCII 分隔线（title=%v rule=%v）:\n%s", foundTitle, foundRule, view)
			}
		})
	}
}
