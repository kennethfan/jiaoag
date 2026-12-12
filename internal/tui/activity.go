package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/kennethfan/jiaoag/internal/domain"
)

// pendingTool 是一次还没回来的工具调用：它在对话里的行号与原文。
//
// 结果回来时改写这一行而不是另起一行——「⚙ 调用」和「↳ 结果」分两行既重复
// 工具名，又把一次动作撑成两三条，跑十几个工具就把前面的对话顶走了。
type pendingTool struct {
	index int
	line  string
}

// tickMsg 只用来让状态栏的耗时每秒走一格。
type tickMsg struct{}

// tickCmd 一秒后发一个 tick；任务结束（activity 清空）后自动停。
func tickCmd() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

// setActivity 记录「此刻在干什么」。相同的动作也重新计时：连续两次 read_file
// 应该各算各的耗时，否则第二个看起来像瞬间完成。
func (m *Model) setActivity(text string) {
	m.activity = text
	m.activityAt = time.Now()
}

// clearActivity 结束当前动作，顺带停掉耗时刷新。
func (m *Model) clearActivity() {
	m.activity = ""
	m.activityAt = time.Time{}
	m.ticking = false
}

// elapsedLabel 把耗时压成 12s / 1m20s 这类短标签。
func elapsedLabel(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	sec := int(d.Seconds())
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	return fmt.Sprintf("%dm%02ds", sec/60, sec%60)
}

// startToolCall 打印调用行并记下位置，等结果回来时合并。
func (m *Model) startToolCall(id, name string, raw json.RawMessage) {
	line := "  ⚙ " + name
	if args := compactArgs(name, raw); args != "" {
		line += " " + args
	}
	m.appendLine(line)
	m.setActivity("执行 " + name)
	if id == "" {
		return
	}
	if m.toolPending == nil {
		m.toolPending = make(map[string]*pendingTool)
	}
	m.toolPending[id] = &pendingTool{index: len(m.dialog) - 1, line: line}
}

// finishToolCall 把结果并回调用行：`⚙ read_file a.go · ✔ 完成（12 ms）`。
func (m *Model) finishToolCall(t domain.ToolResultPayload) {
	// 拒绝、取消、失败是三种结局，拒绝不是「出错」。旧日志只有 ok/error，
	// 仍以 IsError 兜底。
	status, icon := "完成", "✔"
	switch {
	case t.Status == string(domain.ToolDenied):
		status, icon = "已拒绝", "⊘"
	case t.Status == string(domain.ToolCanceled):
		status, icon = "已取消", "⊝"
	case t.IsError:
		status, icon = "出错", "✖"
	}
	suffix := fmt.Sprintf(" · %s %s（%d ms）", icon, status, t.DurationMS)
	if t.ExitCode != nil {
		suffix += fmt.Sprintf(" · 退出码 %d", *t.ExitCode)
	}
	if t.Truncated {
		suffix += " · 输出已截断"
	}
	if t.OutputPath != "" {
		suffix += " · 全文已落盘"
	}
	if t.Tool == "skill" && !t.IsError {
		suffix += " · 技能正文已载入"
	}

	if p, ok := m.toolPending[t.ToolCallID]; ok && t.ToolCallID != "" {
		delete(m.toolPending, t.ToolCallID)
		if p.index >= 0 && p.index < len(m.dialog) && m.dialog[p.index] == p.line {
			m.dialog[p.index] = p.line + suffix
			return
		}
	}
	// 找不到原行（被裁掉、或是重放里缺了调用事件）就单独成行，信息不能丢。
	base := "  ⚙ " + t.Tool
	if base == "  ⚙ " {
		base = "  ⚙ 工具"
	}
	m.appendLine(base + suffix)
}

// compactArgs 把工具参数压成一眼能读的一小段。
//
// 直接铺 JSON 会占掉半行：「read_file {"path":"internal/agent/agent.go"}」
// 不如「read_file internal/agent/agent.go」。认不出的工具退回通用压缩。
func compactArgs(name string, raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return truncateDisplay(compact(string(raw)), 60)
	}
	pick := func(keys ...string) string {
		for _, k := range keys {
			v, ok := m[k]
			if !ok {
				continue
			}
			switch val := v.(type) {
			case string:
				if s := strings.TrimSpace(val); s != "" {
					return s
				}
			case []any:
				parts := make([]string, 0, len(val))
				for _, item := range val {
					if s, ok := item.(string); ok && s != "" {
						parts = append(parts, s)
					}
				}
				if len(parts) > 0 {
					return strings.Join(parts, " ")
				}
			}
		}
		return ""
	}

	var out string
	switch name {
	case "read_file", "write_file", "edit_file":
		out = pick("path")
	case "grep", "glob":
		out = pick("pattern")
	case "run_command", "check_command":
		if out = pick("shell"); out == "" {
			out = pick("argv")
		}
	case "skill", "stop_command":
		out = pick("name", "id")
	case "remember":
		out = pick("text")
	default:
		out = pick("path", "pattern", "query", "name")
	}
	if out == "" {
		return truncateDisplay(compact(string(raw)), 60)
	}
	return truncateDisplay(out, 60)
}
