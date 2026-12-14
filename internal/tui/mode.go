package tui

import (
	tea "charm.land/bubbletea/v2"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/protocol"
)

// 会话工作模式：plan / work / code（ADR-0068）。
//
// 模式只决定「宿主给模型哪些工具」与「追加哪一层提示」，不放宽任何审批：
// 计划模式反而是把写入与命令的工具整个摘掉，代码模式也只是让提示更偏向动手。
// 默认档 work 不显示任何标记——没有档位提示就是「按配置来」。

// modeLabel 是给界面看的中文名。空串按 work 处理。
func modeLabel(mode string) string {
	return domain.SessionMode(mode).Label()
}

// nextMode 是 shift+tab 的循环顺序：work → code → plan → work。
//
// 往「更自主」走一步只需要一次按键，往回收也只需要两次；把 plan 放在
// work 之后而不是之前，是因为大多数人按这个键是想「让它直接改」。
func nextMode(cur string) string {
	switch domain.SessionMode(cur) {
	case domain.ModeCode:
		return string(domain.ModePlan)
	case domain.ModePlan:
		return string(domain.ModeWork)
	}
	return string(domain.ModeCode)
}

// modeChip 是 composer 底行的模式标记。work 不显示：默认档不该占宽度，
// 只有「这一轮工具集被改过」才需要提醒。
func (m *Model) modeChip() string {
	s := m.styler
	switch domain.SessionMode(m.sessionMode) {
	case domain.ModePlan:
		return s.paint(styleWarn, "[计划]")
	case domain.ModeCode:
		return s.paint(styleAccent, "[代码]")
	}
	return ""
}

// cycleMode 让 shift+tab 在三个档位之间转一圈。
func (m *Model) cycleMode() (tea.Model, tea.Cmd) {
	return m.setMode(nextMode(m.sessionMode))
}

// setMode 发送 session.mode，并立刻把档位反映到界面上（服务端回包或事件
// 到达时会再确认一次；两处都写同样的值，重复赋值是无害的）。
//
// 立即更新是有意的：模式决定工具集，用户按下之后马上打字时不该还看到旧档位。
func (m *Model) setMode(name string) (tea.Model, tea.Cmd) {
	mode, err := domain.ParseSessionMode(name)
	if err != nil {
		m.appendLine("⚠ " + err.Error())
		return m, nil
	}
	if m.sessionID == "" {
		m.appendLine("⚠ 尚未建立会话（正在连接），稍后再切换模式")
		return m, nil
	}
	if domain.SessionMode(m.sessionMode) == mode {
		m.appendLine("当前已经是" + mode.Label() + "模式")
		return m, nil
	}
	m.sessionMode = string(mode)
	m.setTabMode(m.sessionID, m.sessionMode)
	return m, sendCmd(m.conn, protocol.TypeSessionMode, protocol.SessionModePayload{
		SessionID: m.sessionID,
		Mode:      string(mode),
	})
}
