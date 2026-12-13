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
	// 连续调用折成一个分组：这一行成为分组里的成员行，默认隐藏，
	// 汇总行显示「4 次调用 · read_file×2 grep run_command · 1.2s」。
	line = m.recordToolCall(id, name, line)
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

	m.finishToolGroupCall(toolCallResult{
		id:         t.ToolCallID,
		name:       t.Tool,
		durationMS: int(t.DurationMS),
		failed:     t.IsError,
		denied:     t.Status == string(domain.ToolDenied),
	})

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

// isTerminalStatus 报告任务是否已经结束。
func isTerminalStatus(status string) bool {
	switch domain.TaskStatus(status) {
	case domain.TaskCompleted, domain.TaskFailed, domain.TaskCanceled:
		return true
	}
	return false
}

// shortElapsed 是「不到一秒用毫秒、否则用 12s / 1m20s」的统一写法。
//
// 回合头与终态摘要都用它：一律显示 0s 会让「几乎瞬间完成」和「没计时」
// 看起来一样。
func shortElapsed(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return elapsedLabel(d)
}

// taskSummaryLine 是任务终态的一行小结：轮数、输入/输出 token、总耗时。
//
// 状态栏只有合计 token，且任务结束后就归零重来；这行留在对话里，回看时
// 还能知道「这一趟花了多少、跑了多久」。计时器在调用后清空，避免下一个
// 任务沿用上一个的起点。
func (m *Model) taskSummaryLine(s domain.TaskStatusPayload) string {
	icon, label := "✔", "已完成"
	switch s.To {
	case domain.TaskFailed:
		icon, label = "✖", "失败"
	case domain.TaskCanceled:
		icon, label = "⊝", "已取消"
	}
	parts := make([]string, 0, 3)
	if s.Round > 0 {
		parts = append(parts, fmt.Sprintf("%d 轮", s.Round))
	}
	if s.PromptTok+s.OutputTok > 0 {
		parts = append(parts, fmt.Sprintf("输入 %s / 输出 %s",
			humanTokens(s.PromptTok), humanTokens(s.OutputTok)))
	}
	if !m.taskStartedAt.IsZero() {
		d := time.Since(m.taskStartedAt)
		parts = append(parts, shortElapsed(d))
		// 生成速度：这是唯一有真实数据的 tok/s（输出 token / 墙钟时长）。
		if s.OutputTok > 0 && d >= 200*time.Millisecond {
			parts = append(parts, fmt.Sprintf("%.0f tok/s", float64(s.OutputTok)/d.Seconds()))
		}
	}
	m.taskStartedAt = time.Time{}
	line := icon + " " + label
	if len(parts) > 0 {
		line += " · " + strings.Join(parts, " · ")
	}
	return line
}
