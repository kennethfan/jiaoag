package tui

import (
	"fmt"
	"strings"
	"time"
)

// 右栏：agent 自身的信息。
//
// 这里是「会随会话变化、但不值得打断对话」的读数：上下文占用、本轮用量、
// 任务状态、工具与技能来源、运行约束（策略 / 执行后端 / 写入审批）。
//
// 分区顺序按「变化频率」排：上下文与任务每秒在动，放最上；约束一整天不变，
// 放最下。窄屏（<120 列）整栏隐藏：宁可没有，也不要挤成 10 个字符一列。
const (
	// sidePad 是右栏内容与竖线的间距。
	sidePad = 2
	// sideBarWidth 是上下文进度条的格数。只用 ASCII，避免 ambiguous width。
	sideBarWidth = 10
)

// sidebarLines 生成右栏的全部行（不带竖线、不补宽）。调用方负责补到整高。
func (m *Model) sidebarLines(width int) []string {
	if width <= sidePad {
		return nil
	}
	s := m.styler
	room := width - sidePad
	lines := make([]string, 0, 32)

	section := func(title string) {
		lines = append(lines, "", s.paint(styleFaint, title))
	}
	kv := func(label, value string) {
		line := s.paint(styleMuted, padDisplay(label, 5)) + value
		lines = append(lines, truncateDisplay(line, room))
	}
	plain := func(text string) {
		lines = append(lines, truncateDisplay(text, room))
	}

	// 多会话时先点名「你现在看的是哪条」：单会话标题已经在顶部标签栏里。
	if len(m.tabs) > 1 {
		if t := m.currentTab(); t != nil {
			title := t.Title
			if title == "" {
				title = "(未命名)"
			}
			plain(s.paint(styleStrong, title))
		}
		plain(s.paint(styleMuted, fmt.Sprintf("%d 条会话 · ctrl+n 切换", len(m.tabs))))
	}

	if m.contextTokens > 0 || m.tokens > 0 || m.round > 0 {
		section("上下文")
		if m.contextTokens > 0 {
			value := humanTokens(m.contextTokens)
			if m.contextBudget > 0 {
				pct := m.contextTokens * 100 / m.contextBudget
				plain(fmt.Sprintf("%s / %s", value, humanBudget(m.contextBudget)))
				plain(s.paint(contextStyle(pct), contextBar(m.contextTokens, m.contextBudget)) +
					s.paint(styleFaint, fmt.Sprintf(" %d%%", pct)))
			} else {
				plain(value)
			}
		}
	}

	if m.sessionModel != "" || m.round > 0 || m.tokens > 0 || len(m.queue) > 0 {
		section("会话")
		if m.sessionModel != "" {
			kv("模型", s.paint(styleStrong, m.sessionModel))
		}
		if m.sessionProvider != "" {
			kv("供应商", s.paint(styleMuted, m.sessionProvider))
		}
		if m.round > 0 {
			kv("轮次", fmt.Sprintf("%d", m.round))
		}
		if m.tokens > 0 {
			kv("用量", humanTokens(m.tokens)+" tok")
		}
		if n := len(m.queue); n > 0 {
			kv("排队", s.paint(styleWarn, fmt.Sprintf("%d", n)))
		}
		if m.costKnown {
			kv("花费", formatUSD(m.costUSD))
			if p, ok := m.priceFor(m.sessionProvider); ok {
				kv("计价", s.paint(styleMuted, fmt.Sprintf("%.2f / %.2f 每 M", p.InputPerMTok, p.OutputPerMTok)))
			}
		}
		if m.forcedModel != "" {
			kv("下一条", s.paint(styleWarn, truncateDisplay(m.forcedModel, room-6)))
		}
		if len(m.forcedSkills) > 0 {
			kv("技能", s.paint(styleWarn, strings.Join(m.forcedSkills, ",")))
		}
	}

	if m.taskStatus != "" || m.activity != "" || m.approval != nil {
		section("任务")
		status := m.statusChip()
		if m.activity != "" {
			status += " " + s.paint(styleMuted, fmt.Sprintf("⏱%s", elapsedLabel(time.Since(m.activityAt))))
		}
		plain(status)
		if m.activity != "" {
			plain(s.paint(styleMuted, truncateDisplay(m.activity, room)))
		}
		if m.taskID != "" {
			plain(s.paint(styleFaint, shortID(m.taskID)))
		}
	}

	if m.sideInfo != nil {
		info := m.sideInfo
		if info.BuiltinTools > 0 || len(m.sideMCP) > 0 || info.Plugins > 0 {
			section("工具")
			counts := make([]string, 0, 3)
			if info.BuiltinTools > 0 {
				counts = append(counts, fmt.Sprintf("内置 %d", info.BuiltinTools))
			}
			if len(m.sideMCP) > 0 {
				counts = append(counts, fmt.Sprintf("MCP %d", len(m.sideMCP)))
			} else if info.MCPServers > 0 {
				counts = append(counts, fmt.Sprintf("MCP %d", info.MCPServers))
			}
			if info.Plugins > 0 {
				counts = append(counts, fmt.Sprintf("插件 %d", info.Plugins))
			}
			plain(s.paint(styleMuted, strings.Join(counts, " · ")))
			for _, srv := range m.sideMCP {
				mark, kind := "○", styleMuted
				if srv.Connected {
					mark, kind = "●", styleOK
				}
				name := srv.Name
				if srv.Tools > 0 {
					name += fmt.Sprintf(" %d", srv.Tools)
				}
				plain(s.paint(kind, mark) + " " + name + s.paint(styleFaint, sourceTag(srv.Source)))
			}
		}
	}

	if n := len(m.skillCatalog); n > 0 {
		section("技能")
		value := fmt.Sprintf("%d 个", n)
		manual := 0
		for _, sk := range m.skillCatalog {
			if sk.Manual {
				manual++
			}
		}
		if manual > 0 {
			value += fmt.Sprintf("（手动 %d）", manual)
		}
		plain(s.paint(styleMuted, value))
	}

	if m.sideInfo != nil {
		info := m.sideInfo
		if info.PolicyVersion != "" || info.Backend != "" || info.WriteApproval != "" {
			section("约束")
			if info.PolicyVersion != "" {
				value := info.PolicyVersion
				if info.PolicyHash != "" {
					value += " " + shortHash(info.PolicyHash)
				}
				kv("策略", s.paint(styleMuted, value))
			}
			if info.Backend != "" {
				kv("执行", s.paint(styleMuted, info.Backend))
			}
			if info.WriteApproval != "" {
				kv("写入", s.paint(styleMuted, info.WriteApproval))
			}
			if info.ProjectMode != "" {
				kv("项目", s.paint(styleMuted, info.ProjectMode))
			}
			if info.MaxRounds > 0 {
				kv("轮数", s.paint(styleMuted, fmt.Sprintf("%d", info.MaxRounds)))
			}
		}
	}

	lines = append(lines, "", s.paint(styleFaint, "/status 看全部 · /mcp 详情"))
	return lines
}

// sourceTag 标出 MCP server 的来源：项目级与全局混在一起时，看不懂为什么
// 多了一台。
func sourceTag(source string) string {
	if source == "project" {
		return " 项目"
	}
	return ""
}

// contextBar 画一条 ASCII 进度条：只用 # 与 -，宽度确定，不会因字体变形。
func contextBar(tokens, budget int) string {
	if budget <= 0 {
		return ""
	}
	filled := tokens * sideBarWidth / budget
	if filled > sideBarWidth {
		filled = sideBarWidth
	}
	if filled < 0 {
		filled = 0
	}
	return "[" + strings.Repeat("#", filled) + strings.Repeat("-", sideBarWidth-filled) + "]"
}

// contextStyle 让接近预算的占用开始显眼：80% 是压缩触发线，那里换色才有
// 信息量，而不是一到 50% 就一片黄。
func contextStyle(pct int) style {
	switch {
	case pct >= 80:
		return styleErr
	case pct >= 60:
		return styleWarn
	}
	return styleOK
}

// renderSidebar 把右栏补成恰好 height 行、width 列。
//
// 内容不够就留白，多了就截断——它不滚动：侧栏滚起来就没法"扫一眼"了。
func (m *Model) renderSidebar(width, height int) []string {
	rows := m.sidebarLines(width)
	out := make([]string, 0, height)
	for i := 0; i < height; i++ {
		row := ""
		if i < len(rows) {
			row = truncateDisplay(rows[i], width-sidePad)
		}
		out = append(out, m.styler.paint(stylePlain, "  ")+row)
	}
	return out
}
