package tui

import (
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/kennethfan/jiaoag/internal/protocol"
)

// statusPanelView 是 /status 的内容：运行时的静态自述。
//
// 它回答的是「这个 agent 现在受什么约束」——策略版本、执行后端、写入要不要
// 审批、预算与并发、工具来源。这些此前只散落在配置文件和启动日志里，而它们
// 恰恰决定同一个 prompt 的后果。
type statusPanelView struct {
	info protocol.RuntimeInfoPayload
}

// statusPanelHeight 是面板正文的最大行数：超出的部分靠终端高度裁，
// 与其它面板一致。
const statusPanelHeight = 16

func newStatusPanel(info protocol.RuntimeInfoPayload) *statusPanelView {
	return &statusPanelView{info: info}
}

// handleStatusKey 只处理关闭与刷新：这是只读面板。
func (m *Model) handleStatusKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "esc", "enter", "q":
		m.statusPanel = nil
		return m, nil
	case "r":
		return m, sendCmd(m.conn, protocol.TypeRuntimeInfo, struct{}{})
	}
	return m, nil
}

func (m *Model) renderStatusPanel() string {
	s := m.styler
	var b strings.Builder
	fmt.Fprintf(&b, "%s%s\n",
		s.paint(styleAccent, "ⓘ 运行时"),
		s.paint(styleMuted, fmt.Sprintf("（%s，版本 %s）", emptyDash(m.statusPanel.info.Kind), emptyDash(m.statusPanel.info.ServerVersion))))
	b.WriteString(s.paint(styleMuted, strings.Repeat("─", panelWidth)) + "\n")
	for _, row := range statusRows(m.statusPanel.info) {
		fmt.Fprintf(&b, "%s%s\n", s.paint(styleMuted, padDisplay(row[0], 10)), row[1])
	}
	b.WriteString(s.paint(styleMuted, strings.Repeat("─", panelWidth)) + "\n")
	b.WriteString(s.paint(styleMuted, "[r] 刷新  [esc] 关闭") + "\n")
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	if len(lines) > statusPanelHeight+4 {
		lines = lines[:statusPanelHeight+4]
	}
	return strings.Join(lines, "\n")
}

// statusRows 把自述摊成「标签 / 值」两列。
//
// 空值不占一行：没配 MCP、没启插件时，那些行只会制造噪音。
func statusRows(in protocol.RuntimeInfoPayload) [][2]string {
	rows := [][2]string{}
	add := func(label, value string) {
		if strings.TrimSpace(value) != "" {
			rows = append(rows, [2]string{label, value})
		}
	}
	if in.Workspace != "" {
		add("工作区", abbrevPath(in.Workspace))
	}
	if in.RuntimeID != "" {
		add("运行时", in.RuntimeID)
	}
	if in.PolicyVersion != "" {
		value := in.PolicyVersion
		if in.PolicyRules > 0 {
			value += fmt.Sprintf(" · %d 条规则", in.PolicyRules)
		}
		if in.PolicyHash != "" {
			value += " · " + shortHash(in.PolicyHash)
		}
		add("策略", value)
	}
	if in.Backend != "" {
		add("执行", in.Backend)
	}
	if in.WriteApproval != "" {
		add("写入审批", writeApprovalLabel(in.WriteApproval))
	}
	if in.ProjectMode != "" {
		add("项目扩展", in.ProjectMode)
	}
	if in.TeamDir != "" {
		v := abbrevPath(in.TeamDir)
		var parts []string
		if in.TeamPrompts > 0 {
			parts = append(parts, fmt.Sprintf("提示 %d 个", in.TeamPrompts))
		}
		if in.TeamSkills > 0 {
			parts = append(parts, fmt.Sprintf("技能 %d 个", in.TeamSkills))
		}
		if in.TeamMemory {
			parts = append(parts, "记忆 1 份")
		}
		if len(parts) > 0 {
			v += " · " + strings.Join(parts, " · ")
		}
		if in.TeamDigest != "" {
			v += " · " + shortHash(in.TeamDigest)
		}
		add("团队资产", v)
	} else if in.TeamMemory {
		add("团队资产", ".jiaoag/memory/team.md · 记忆 1 份")
	} else {
		add("团队资产", "未配置")
	}
	budget := make([]string, 0, 3)
	if in.MaxRounds > 0 {
		budget = append(budget, fmt.Sprintf("%d 轮", in.MaxRounds))
	} else {
		budget = append(budget, "轮次不限")
	}
	if in.MaxConcurrentTasks > 0 {
		budget = append(budget, fmt.Sprintf("并发 %d", in.MaxConcurrentTasks))
	}
	if in.ContextBudgetTokens > 0 {
		budget = append(budget, "上下文 "+humanBudget(in.ContextBudgetTokens))
	}
	add("预算", strings.Join(budget, " · "))
	if in.ApprovalTTL != "" {
		add("本会话放行", in.ApprovalTTL)
	}
	tools := make([]string, 0, 3)
	if in.BuiltinTools > 0 {
		tools = append(tools, fmt.Sprintf("内置 %d", in.BuiltinTools))
	}
	if in.MCPServers > 0 {
		tools = append(tools, fmt.Sprintf("MCP %d 台", in.MCPServers))
	}
	if in.Plugins > 0 {
		tools = append(tools, fmt.Sprintf("插件 %d 台", in.Plugins))
	}
	add("工具", strings.Join(tools, " · "))
	if in.Skills > 0 {
		value := fmt.Sprintf("%d 个", in.Skills)
		if in.ManualSkills > 0 {
			value += fmt.Sprintf("（仅手动 %d）", in.ManualSkills)
		}
		add("技能", value)
	}
	if in.DBPath != "" {
		add("数据库", abbrevPath(in.DBPath))
	}
	add("更多", "/mcp · /ps · /allow · /sessions")
	return rows
}

// writeApprovalLabel 把配置值翻成人话：值本身是内部名，改的是行为。
func writeApprovalLabel(mode string) string {
	switch mode {
	case "workspace":
		return "workspace（工作区与临时目录免审）"
	case "always":
		return "always（每次写入都问）"
	case "off":
		return "off（全部免审）"
	}
	return mode
}

// abbrevPath 把主目录缩成 ~，过长时保留头尾（路径的头部是项目、尾部是文件名）。
func abbrevPath(path string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(path, home) {
		path = "~" + strings.TrimPrefix(path, home)
	}
	if displayWidth(path) <= 44 {
		return path
	}
	return truncateMiddle(path, 44)
}

// shortHash 取策略指纹前 12 位：足够比对，又不占满一行。
func shortHash(hash string) string {
	if len(hash) <= 12 {
		return hash
	}
	return hash[:12]
}

func emptyDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "未知"
	}
	return s
}
