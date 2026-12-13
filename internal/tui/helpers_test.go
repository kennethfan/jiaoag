package tui

import "strings"

// 两栏布局之后，底部信息分成两处：
//   - composer 框内底行：模型、任务状态、队列、当前动作、临时提示、键位；
//   - 状态行：连接、工作目录、上下文百分比、累计 token。
//
// 测试用这两个辅助取纯文本，避免每条用例自己去拼。
func footerText(m *Model, width int, modal bool) string {
	return stripANSI(strings.Join(m.composerLines(width, modal), "\n"))
}

func statusText(m *Model, width int) string {
	return stripANSI(m.statusLine(width))
}
