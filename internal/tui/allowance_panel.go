package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/kennethfan/jiaoag/internal/protocol"
)

// allowancePanelView 是 /allow 打开的面板：本会话里「不再问一次」的放行。
//
// 粒度放宽到「同类操作」之后，光有一句「已放行」不够——必须能看到放行了
// 什么、什么时候过期，并能就地收回。
type allowancePanelView struct {
	entries  []protocol.AllowanceEntry
	selected int
	offset   int
	confirm  string
}

const allowancePanelHeight = 10

func newAllowancePanel(entries []protocol.AllowanceEntry) *allowancePanelView {
	return &allowancePanelView{entries: entries}
}

func (v *allowancePanelView) current() *protocol.AllowanceEntry {
	if v.selected < 0 || v.selected >= len(v.entries) {
		return nil
	}
	return &v.entries[v.selected]
}

func (m *Model) handleAllowanceKey(key string) (tea.Model, tea.Cmd) {
	v := m.allowancePanel
	switch key {
	case "esc":
		m.allowancePanel = nil
		return m, nil
	case "up", "k":
		if v.selected > 0 {
			v.selected--
		}
		v.confirm = ""
	case "down", "j":
		if v.selected < len(v.entries)-1 {
			v.selected++
		}
		v.confirm = ""
	case "r":
		v.confirm = ""
		return m, sendCmd(m.conn, protocol.TypeAllowanceList,
			protocol.AllowanceListPayload{SessionID: m.sessionID})
	case "d":
		e := v.current()
		if e == nil {
			return m, nil
		}
		if v.confirm != "d" {
			v.confirm = "d"
			m.appendLine("再次按 d 撤销这条放行（之后的同类操作会重新询问）")
			return m, nil
		}
		v.confirm = ""
		return m, sendCmd(m.conn, protocol.TypeAllowanceRevoke, protocol.AllowanceRevokePayload{
			SessionID: m.sessionID,
			Key:       e.Key,
		})
	}
	if v.selected < v.offset {
		v.offset = v.selected
	}
	if v.selected >= v.offset+allowancePanelHeight {
		v.offset = v.selected - allowancePanelHeight + 1
	}
	return m, nil
}

func (m *Model) renderAllowancePanel() string {
	v := m.allowancePanel
	var b strings.Builder
	fmt.Fprintf(&b, "✓ 本会话放行（%d 条）\n", len(v.entries))
	b.WriteString(strings.Repeat("─", panelWidth))
	b.WriteByte('\n')
	end := v.offset + allowancePanelHeight
	if end > len(v.entries) {
		end = len(v.entries)
	}
	for i := v.offset; i < end; i++ {
		b.WriteString(strings.Join(wrapText(allowanceLine(v.entries[i], i == v.selected, time.Now()), panelWidth), "\n"))
		b.WriteByte('\n')
	}
	if v.confirm == "d" {
		b.WriteString("再按一次 d 撤销；其它键取消")
	} else {
		b.WriteString("[↑↓/jk] 选择  [d] 撤销  [r] 刷新  [esc] 关闭")
	}
	return b.String()
}

// allowanceLine 渲染一条放行：标签、剩余时间、键的形状提示。
func allowanceLine(e protocol.AllowanceEntry, selected bool, now time.Time) string {
	marker := "  "
	if selected {
		marker = "▶ "
	}
	label := strings.TrimSpace(e.Label)
	if label == "" {
		label = e.Key
	}
	parts := []string{marker + label}
	if e.ExpiresAt > 0 {
		left := time.Until(time.UnixMilli(e.ExpiresAt))
		if now.IsZero() {
			left = 0
		}
		parts = append(parts, "剩余 "+leftLabel(left))
	}
	if scope, ok := strings.CutPrefix(e.Key, "scope:"); ok {
		parts = append(parts, "同类 "+scope)
	} else {
		parts = append(parts, "精确")
	}
	return strings.Join(parts, " · ")
}

// leftLabel 把剩余时间说成人话：超过一天就不再精确到分钟。
func leftLabel(d time.Duration) string {
	if d <= 0 {
		return "已到期"
	}
	if d >= 24*time.Hour {
		return fmt.Sprintf("%d 天", int(d.Hours()/24))
	}
	if d >= time.Hour {
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%d 分钟", int(d.Minutes())+1)
}
