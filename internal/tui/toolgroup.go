package tui

import (
	"fmt"
	"strings"
)

// 工具调用分组：同一轮里连续的工具调用折成一行汇总，成员行默认隐藏。
//
// 为什么不是「每次调用一行」：跑十个工具就是十行，加上输出预览能把前面
// 的对话整段顶走；而人真正要看的是「这一轮做了什么、花多久、有没有出错」，
// 细节按需展开就够。
//
// 实现方式刻意不用行号：对话会裁头、折叠行会插删，行号随时失效。成员行与
// 汇总行各自带一个私有前缀（见 toolGroupMemberMark/toolGroupSumMark），前缀
// 里是分组 id，渲染时按 id 查分组决定隐藏还是显示。前缀只在内存里，回放时
// 由同一条 assistant.message / tool.result 重新生成，复制时会被剥掉。
const (
	// toolGroupMemberMark 标记一条属于某分组的工具调用行。
	toolGroupMemberMark = "\x01"
	// toolGroupSumMark 标记分组的汇总行。
	toolGroupSumMark = "\x02"
)

// toolGroup 是一次连续工具调用的统计。只存计数与耗时，不存正文——
// 正文仍在 m.dialog 里，展开就是把它们放出来。
type toolGroup struct {
	id string
	// names 是工具名到次数的映射，order 记住首次出现顺序，让汇总稳定。
	names    map[string]int
	order    []string
	calls    int
	finished int
	failed   int
	denied   int
	// elapsedMS 是已完成调用的耗时之和。
	elapsedMS int
	// running 是最近一个还没回来的工具名，空表示都收尾了。
	running  string
	expanded bool
}

// summary 是汇总行的文字。
//
// 按「人怎么理解工作」分类计数（命令 / 编辑 / 读取），而不是按工具名堆叠：
// 模型换了工具（grep 换 rg）时，这一行不该跟着变样。
func (g *toolGroup) summary() string {
	var commands, edits, reads, others int
	for _, name := range g.order {
		n := g.names[name]
		switch name {
		case "run_command", "check_command", "stop_command":
			commands += n
		case "write_file", "edit_file", "remember":
			edits += n
		case "read_file", "grep", "glob", "git_status", "git_diff", "git_log", "read_output":
			reads += n
		default:
			others += n
		}
	}
	parts := make([]string, 0, 5)
	if commands > 0 {
		parts = append(parts, fmt.Sprintf("%d 次命令", commands))
	}
	if edits > 0 {
		parts = append(parts, fmt.Sprintf("%d 次编辑", edits))
	}
	if reads > 0 {
		parts = append(parts, fmt.Sprintf("%d 次读取", reads))
	}
	if others > 0 {
		parts = append(parts, fmt.Sprintf("%d 次调用", others))
	}
	line := "+ " + strings.Join(parts, " · ")
	if g.elapsedMS > 0 {
		line += " · " + toolGroupElapsed(g.elapsedMS)
	}
	if g.failed > 0 {
		line += fmt.Sprintf(" · %d 出错", g.failed)
	}
	if g.denied > 0 {
		line += fmt.Sprintf(" · %d 拒绝", g.denied)
	}
	if g.running != "" {
		line += " · 进行中 " + g.running
	}
	if g.calls > 1 {
		if g.expanded {
			line += " · ctrl+o 收起"
		} else {
			line += " · ctrl+o 展开"
		}
	}
	return line
}

// toolGroupElapsed 把毫秒压成 0.8s / 12s / 1m20s。
func toolGroupElapsed(ms int) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	sec := float64(ms) / 1000
	if sec < 60 {
		if sec < 10 {
			return fmt.Sprintf("%.1fs", sec)
		}
		return fmt.Sprintf("%.0fs", sec)
	}
	total := int(sec)
	return fmt.Sprintf("%dm%02ds", total/60, total%60)
}

// memberLine 给工具调用行加上分组前缀。
func memberLine(gid, text string) string {
	return toolGroupMemberMark + gid + toolGroupMemberMark + text
}

// summaryLine 给汇总行加上分组前缀。
func summaryLine(gid, text string) string {
	return toolGroupSumMark + gid + toolGroupSumMark + text
}

// splitToolMark 拆出行首的私有前缀：返回分组 id、行类型（1=成员，2=汇总）、
// 去掉前缀后的文字。没有前缀时 kind 为 0。
func splitToolMark(line string) (gid string, kind byte, text string) {
	if len(line) < 3 {
		return "", 0, line
	}
	switch line[0] {
	case toolGroupMemberMark[0]:
		kind = 1
	case toolGroupSumMark[0]:
		kind = 2
	default:
		return "", 0, line
	}
	rest := line[1:]
	end := strings.IndexByte(rest, line[0])
	if end <= 0 {
		return "", 0, line
	}
	return rest[:end], kind, rest[end+1:]
}

// startToolGroup 为一次新的连续调用建分组，并在对话里先放一行占位汇总。
func (m *Model) startToolGroup() *toolGroup {
	m.toolGroupSeq++
	g := &toolGroup{
		id:    fmt.Sprintf("g%d", m.toolGroupSeq),
		names: make(map[string]int),
	}
	if m.toolGroups == nil {
		m.toolGroups = make(map[string]*toolGroup)
	}
	m.toolGroups[g.id] = g
	m.toolGroupList = append(m.toolGroupList, g)
	m.toolGroupActive = g
	m.appendLine(summaryLine(g.id, g.summary()))
	return g
}

// recordToolCall 把一次调用记进当前分组，返回真正写进对话的成员行（带前缀）。
//
// 上一行不是工具行时另起一组：模型插话、用户提问、轮次分隔线都算断点。
func (m *Model) recordToolCall(id, name, text string) string {
	g := m.toolGroupActive
	if g == nil {
		g = m.startToolGroup()
	}
	g.calls++
	if g.names[name] == 0 {
		g.order = append(g.order, name)
	}
	g.names[name]++
	g.running = name
	if id != "" {
		if m.toolGroupOf == nil {
			m.toolGroupOf = make(map[string]*toolGroup)
		}
		m.toolGroupOf[id] = g
	}
	line := memberLine(g.id, text)
	m.appendLine(line)
	// 汇总行要跟着次数变（「1 次调用」→「2 次调用」）。
	m.refreshToolGroup(g)
	return line
}

// finishToolGroupCall 把结果记进分组并把汇总行刷新一次。
func (m *Model) finishToolGroupCall(t toolCallResult) {
	id := t.id
	if id == "" || m.toolGroupOf == nil {
		return
	}
	g, ok := m.toolGroupOf[id]
	if !ok {
		return
	}
	delete(m.toolGroupOf, id)
	g.finished++
	g.elapsedMS += t.durationMS
	switch {
	case t.denied:
		g.denied++
	case t.failed:
		g.failed++
	}
	if g.running == t.name {
		g.running = ""
	}
	m.refreshToolGroup(g)
}

// toolCallResult 是 finishToolCall 传给分组的摘要，避免分组代码依赖
// domain.ToolResultPayload 的全部字段。
type toolCallResult struct {
	id         string
	name       string
	durationMS int
	failed     bool
	denied     bool
}

// refreshToolGroup 就地改写汇总行。用 id 前缀定位而不是行号：折叠展开、
// 裁头都会移动行号，前缀永远跟着行。
func (m *Model) refreshToolGroup(g *toolGroup) {
	prefix := toolGroupSumMark + g.id + toolGroupSumMark
	for i, line := range m.dialog {
		if strings.HasPrefix(line, prefix) {
			m.dialog[i] = prefix + g.summary()
			return
		}
	}
}

// toggleLastToolGroup 是键盘入口：ctrl+o 展开/收起最近一组工具活动。
//
// 鼠标点汇总行只有"知道去点哪儿"的人才会用；键盘要有一条可发现的路。
func (m *Model) toggleLastToolGroup() bool {
	for i := len(m.toolGroupList) - 1; i >= 0; i-- {
		g := m.toolGroupList[i]
		if g.calls < 2 {
			continue
		}
		g.expanded = !g.expanded
		m.refreshToolGroup(g)
		return true
	}
	return false
}

// toggleToolGroupAt 在点中汇总行时展开/收起分组。返回 false 表示这一行
// 不是可折叠的汇总行。
func (m *Model) toggleToolGroupAt(dialogIndex int) bool {
	if dialogIndex < 0 || dialogIndex >= len(m.dialog) {
		return false
	}
	gid, kind, _ := splitToolMark(m.dialog[dialogIndex])
	if kind != 2 {
		return false
	}
	g, ok := m.toolGroups[gid]
	if !ok || g.calls < 2 {
		return false
	}
	g.expanded = !g.expanded
	m.refreshToolGroup(g)
	return true
}

// groupLineVisible 决定一行工具分组文字此刻是否渲染。
//
// 规则：
//   - 汇总行：调用数 ≥2 时显示（1 次时显示调用行本身，更具体）。
//   - 成员行：1 次调用、或已展开、或汇总行已被裁掉时显示。
//
// present 是本帧对话里还在的汇总分组集合：汇总行被裁头裁掉后，隐藏成员行
// 就等于把这段历史删了，必须退化成逐行显示。
func (m *Model) groupLineVisible(gid string, kind byte, present map[string]bool) bool {
	g, ok := m.toolGroups[gid]
	if !ok {
		return true
	}
	switch kind {
	case 2:
		return g.calls >= 2 || g.expanded
	default:
		if !present[gid] {
			return true
		}
		return g.calls < 2 || g.expanded
	}
}

// toolGroupReset 在重置视图时丢掉分组状态：回放会重新生成。
func (m *Model) toolGroupReset() {
	m.toolGroups = nil
	m.toolGroupList = nil
	m.toolGroupOf = nil
	m.toolGroupActive = nil
	m.toolGroupSeq = 0
}
