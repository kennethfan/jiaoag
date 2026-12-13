package tui

import (
	"fmt"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// /usage 面板：本会话的用量与花费明细。
//
// 数据全部来自本地累计（`task.status` 终态里的 token 数）与 provider 配置里的
// 单价，不额外请求服务端。花费是估算：缓存命中、阶梯价、折扣都不在内。
func (m *Model) renderUsagePanel() string {
	s := m.styler
	var b strings.Builder
	fmt.Fprintf(&b, "%s%s\n", s.paint(styleAccent, "↗ 用量"),
		s.paint(styleMuted, "（本会话 · 本次运行）"))
	b.WriteString(s.paint(styleFaint, strings.Repeat("-", panelWidth)) + "\n")

	row := func(label, value string) {
		fmt.Fprintf(&b, "%s%s\n", s.paint(styleMuted, padDisplay(label, 8)), value)
	}
	if m.usageTasks == 0 {
		b.WriteString(s.paint(styleMuted, "还没有完成的任务。") + "\n")
	} else {
		row("任务", fmt.Sprintf("%d 个", m.usageTasks))
		row("输入", humanTokens(m.usagePrompt)+" tok")
		row("输出", humanTokens(m.usageOutput)+" tok")
		row("合计", humanTokens(m.usagePrompt+m.usageOutput)+" tok")
		if m.costKnown {
			row("花费", formatUSD(m.costUSD)+s.paint(styleFaint, " 估算"))
		} else {
			row("花费", s.paint(styleFaint, "未配置单价（providers[].pricing）"))
		}
		if p, ok := m.priceFor(m.sessionProvider); ok {
			row("计价", fmt.Sprintf("%.2f / %.2f 每 M", p.InputPerMTok, p.OutputPerMTok))
		}
	}
	b.WriteString(s.paint(styleFaint, strings.Repeat("-", panelWidth)) + "\n")

	if len(m.usageByModel) > 0 {
		b.WriteString(s.paint(styleMuted, "按模型") + "\n")
		names := make([]string, 0, len(m.usageByModel))
		for name := range m.usageByModel {
			names = append(names, name)
		}
		sort.Slice(names, func(i, j int) bool {
			return m.usageByModel[names[i]].tasks > m.usageByModel[names[j]].tasks
		})
		for _, name := range names {
			u := m.usageByModel[name]
			line := fmt.Sprintf("  %s %s",
				truncateDisplay(name, 28),
				s.paint(styleFaint, fmt.Sprintf("%d 任务 · %s / %s",
					u.tasks, humanTokens(u.prompt), humanTokens(u.output))))
			b.WriteString(line + "\n")
		}
		b.WriteString(s.paint(styleFaint, strings.Repeat("-", panelWidth)) + "\n")
	}

	if m.contextTokens > 0 {
		value := humanTokens(m.contextTokens)
		if m.contextBudget > 0 {
			value += fmt.Sprintf(" / %s (%d%%)", humanBudget(m.contextBudget),
				m.contextTokens*100/m.contextBudget)
		}
		fmt.Fprintf(&b, "%s%s\n", s.paint(styleMuted, padDisplay("上下文", 8)), value)
	}
	b.WriteString(s.paint(styleMuted, "[esc] 关闭") + "\n")
	return b.String()
}

// handleUsageKey 只处理关闭：这是只读面板，没有可执行的动作。
func (m *Model) handleUsageKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "esc", "enter", "q":
		m.usagePanel = false
	}
	return m, nil
}
