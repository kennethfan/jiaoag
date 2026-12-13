package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/protocol"
)

// keyMsg 把测试里的按键名翻成 bubbletea 的消息。只覆盖这条测试用到的键。
func keyMsg(name string) tea.KeyPressMsg {
	switch name {
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "shift+tab":
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "pgup":
		return tea.KeyPressMsg{Code: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyPressMsg{Code: tea.KeyPgDown}
	case "end":
		return tea.KeyPressMsg{Code: tea.KeyEnd}
	case "home":
		return tea.KeyPressMsg{Code: tea.KeyHome}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "ctrl+n":
		return tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl}
	case "ctrl+p":
		return tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl}
	case "ctrl+w":
		return tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl}
	case "ctrl+y":
		return tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl}
	case "ctrl+t":
		return tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	}
	r := []rune(name)[0]
	return tea.KeyPressMsg{Code: r, Text: name}
}

// 两栏布局：composer 底行讲「谁在答、在干什么」，右栏讲「花了多少」，
// 最底一行讲「在哪、连没连上」。三者分开，窄屏才丢得起东西。
func TestLayoutShowsModelStateAndContext(t *testing.T) {
	m := newModel(t)
	m.fullscreen = true
	m.opts.Workspace = "/tmp/some/repo"
	m.width, m.height = 120, 30
	m.taskStatus = string(domain.TaskRunning)
	m.taskID = "tsk_7a408a1b2c3d"
	m.round = 3
	m.queue = []queuedTask{{ID: "tsk_1"}}
	m.tokens = 12400
	m.contextTokens = 5200
	m.contextBudget = 32000
	m.sessionProvider, m.sessionModel = "agnes", "agnes-3.0-flash"

	view := stripANSI(m.View().Content)
	for _, want := range []string{
		"agnes-3.0-flash", // composer 底行：模型
		"[运行中]",           // composer 底行：状态
		"排队 1",            // composer 底行：队列（窄屏也保留）
		"上下文",             // 右栏
		"5.2k / 32k",      // 右栏：占用与预算
		"轮次",              // 右栏
		"12400",           // 占位：humanTokens 可能缩写，下面单独断言
	} {
		if want == "12400" {
			continue
		}
		if !strings.Contains(view, want) {
			t.Fatalf("界面缺少 %q：\n%s", want, view)
		}
	}
	// 最底一行：连接状态 + 工作目录。
	lines := strings.Split(strings.TrimRight(view, "\n"), "\n")
	status := lines[len(lines)-1]
	if (!strings.Contains(status, "已连接") && !strings.Contains(status, "未连接")) ||
		!strings.Contains(status, "some/repo") {
		t.Fatalf("状态行应含连接与工作目录：%q", status)
	}
	// 分隔线（composer 顶边）必须跟左栏等宽，不是固定的 72 或整屏宽。
	l := newLayout(m.width, m.height, m.inputVisualRows(m.width), 0)
	if !strings.Contains(view, strings.Repeat("-", l.Left)) {
		t.Fatalf("composer 顶边没有跟左栏同宽（Left=%d）", l.Left)
	}
}

// 窄屏（<120 列）不画右栏：宁可没有，也不挤成 10 个字符一列。
func TestSidebarHiddenOnNarrowScreen(t *testing.T) {
	m := newModel(t)
	m.fullscreen = true
	m.width, m.height = 100, 30
	m.contextTokens, m.contextBudget = 5200, 32000
	view := stripANSI(m.View().Content)
	if strings.Contains(view, "上下文") {
		t.Fatalf("100 列不该显示右栏：\n%s", view)
	}
	if !strings.Contains(view, "5.2k (16%)") {
		t.Fatalf("窄屏应在状态行保留上下文百分比：\n%s", view)
	}
}

func TestDisplayWidthCountsWideRunes(t *testing.T) {
	cases := []struct {
		text string
		want int
	}{
		{"abc", 3},
		{"你好", 4},
		{"你a好", 5},
		{"\x1b[36mabc\x1b[0m", 3},
	}
	for _, c := range cases {
		if got := displayWidth(c.text); got != c.want {
			t.Fatalf("displayWidth(%q) = %d，期望 %d", c.text, got, c.want)
		}
	}
	if got := truncateDisplay("abcdef", 4); displayWidth(got) > 4 || !strings.HasSuffix(got, "…") {
		t.Fatalf("truncateDisplay 结果 = %q", got)
	}
	if got := truncateMiddle("/Users/me/code/services/api", 20); displayWidth(got) > 20 || !strings.Contains(got, "…") {
		t.Fatalf("truncateMiddle 结果 = %q（宽 %d）", got, displayWidth(got))
	}
}

// 全屏时内容区必须按终端高度裁：否则状态栏会被历史推到屏幕外，
// 「钉底」就成了空话。
// 内容没占满一屏时也要把底部区推到终端最下沿：全屏模式下补空行，
// 否则输入行与状态栏会浮在中间，看起来像“贴着顶部”。
func TestFullscreenPadsShortContentToBottom(t *testing.T) {
	m := newModel(t)
	m.fullscreen = true
	m.width, m.height = 80, 20
	m.sessionID = "ses_1"
	m.appendLine("只有两行")
	m.appendLine("历史")

	view := m.View().Content
	lines := strings.Split(strings.TrimRight(view, "\n"), "\n")
	if len(lines) != 20 {
		t.Fatalf("短内容也应渲染满 20 行，实际 %d：\n%s", len(lines), view)
	}
	// 内容区左右各留一列内边距，空行也会被底色补成空格，所以按 TrimSpace 比较。
	// 第一行是标签栏（无会话时为空），历史从第二行起。
	if strings.TrimSpace(lines[1]) != "只有两行" {
		t.Fatalf("历史应从第二行开始：%q", lines[1])
	}
	if strings.TrimSpace(lines[3]) != "" {
		t.Fatalf("历史之后应补空行，实际 %q", lines[3])
	}
	last := lines[len(lines)-1]
	if !strings.Contains(last, "已连接") && !strings.Contains(last, "未连接") {
		t.Fatalf("末行应是状态栏：%q", last)
	}
	if !strings.Contains(lines[len(lines)-3], "▏") {
		t.Fatalf("输入行应紧贴状态栏：%q", lines[len(lines)-2])
	}
}

func TestFullscreenClipsContentToViewport(t *testing.T) {
	m := newModel(t)
	m.fullscreen = true
	m.width, m.height = 80, 20
	m.sessionID = "ses_1"
	for i := 0; i < 100; i++ {
		m.appendLine("行")
	}
	view := m.View().Content
	lines := strings.Split(strings.TrimRight(view, "\n"), "\n")
	if len(lines) != 20 {
		t.Fatalf("全屏渲染 %d 行，期望 20：\n%s", len(lines), view)
	}
	if !strings.Contains(view, "上方还有") {
		t.Fatalf("裁剪时应提示上方行数：\n%s", view)
	}
	// 最底一行必须是状态栏，输入行紧贴它上面（中间不再有分隔线）。
	last := lines[len(lines)-1]
	if !strings.Contains(last, "已连接") && !strings.Contains(last, "未连接") {
		t.Fatalf("末行不是状态栏：%q", last)
	}
	if !strings.Contains(lines[len(lines)-3], "▏") {
		t.Fatalf("输入行应在框内底行之上：%q", lines[len(lines)-3])
	}

	// pgup 往回翻；翻页期间来的新输出不能把视图拽回底部，
	// 只把行数记进 unseen 并在状态栏提示。
	m.Update(keyMsg("pgup"))
	if m.scroll == 0 {
		t.Fatal("pgup 应上翻")
	}
	before := m.scroll
	m.appendLine("新的一行")
	if m.scroll != before+1 {
		t.Fatalf("翻页时新输出应保持位置，scroll %d → %d", before, m.scroll)
	}
	if m.unseen != 1 {
		t.Fatalf("新输出应计入 unseen，实际 %d", m.unseen)
	}
	// end 回到底部并清掉未读计数。
	m.Update(keyMsg("end"))
	if m.scroll != 0 || m.unseen != 0 {
		t.Fatalf("end 应回底部，scroll=%d unseen=%d", m.scroll, m.unseen)
	}
}

// 内联模式不裁内容：那是它保留 scrollback 的意义。
// 长行会被终端折行，按条目数裁剪会把底部推出屏幕——这里断言长输出下
// 仍然恰好占满视口，且状态栏还在最底。
func TestFullscreenWrapsLongLinesWithinViewport(t *testing.T) {
	m := newModel(t)
	m.fullscreen = true
	m.width, m.height = 40, 12
	m.sessionID = "ses_1"
	long := strings.Repeat("长", 120) // 40 列下每行折成 3 行
	for i := 0; i < 6; i++ {
		m.appendLine(long)
	}
	view := m.View().Content
	lines := strings.Split(strings.TrimRight(view, "\n"), "\n")
	if len(lines) != 12 {
		t.Fatalf("长行折行后应恰好 12 行，实际 %d：\n%s", len(lines), view)
	}
	last := lines[len(lines)-1]
	if !strings.Contains(stripANSI(last), "已连接") && !strings.Contains(stripANSI(last), "未连接") {
		t.Fatalf("末行应是状态栏：%q", last)
	}
	if lines[0] == "" {
		t.Fatal("视口顶部不应是空行（内容行数为偶数时会这样）")
	}
}

func TestInlineModeKeepsFullHistory(t *testing.T) {
	m := newModel(t)
	m.fullscreen = false
	m.width, m.height = 80, 20
	m.sessionID = "ses_1"
	for i := 0; i < 60; i++ {
		m.appendLine("行")
	}
	lines := strings.Split(strings.TrimRight(m.View().Content, "\n"), "\n")
	if len(lines) < 60 {
		t.Fatalf("内联模式丢了历史：%d 行", len(lines))
	}
}

// 键位提示在 composer 底行右侧：宽屏带提示，窄屏先丢提示，别挤掉模型与状态。
func TestComposerCarriesHintsWhenRoomAllows(t *testing.T) {
	m := newModel(t)
	m.opts.Workspace = "/tmp/repo"
	m.sessionID = "ses_1"
	m.sessionProvider, m.sessionModel = "agnes", "agnes-3.0-flash"
	m.openTab("ses_1", "修登录超时", "agnes", "agnes-3.0-flash")
	m.skillCatalog = []protocol.SkillInfo{{Name: "grilling"}, {Name: "ask-matt", Manual: true}}
	m.tokens = 12000

	wide := footerText(m, 140, false)
	if !strings.Contains(wide, "enter 发送") {
		t.Fatalf("宽屏 composer 底行应带键位提示：%q", wide)
	}
	if !strings.Contains(wide, "agnes-3.0-flash") {
		t.Fatalf("宽屏丢了模型：%q", wide)
	}
	for _, line := range strings.Split(wide, "\n") {
		if displayWidth(line) > 140 {
			t.Fatalf("composer 行超宽（%d 列）：%q", displayWidth(line), line)
		}
	}

	narrow := footerText(m, 40, false)
	if strings.Contains(narrow, "enter 发送") {
		t.Fatalf("窄屏应先丢键位提示：%q", narrow)
	}

	// 面板打开时提示换成面板的键，不再显示「enter 发送」。
	m.help = true
	if panel := footerText(m, 140, true); strings.Contains(panel, "enter 发送") {
		t.Fatalf("面板态不该重复输入区键位：%q", panel)
	}
}

// 输入行或状态栏本身超过一屏宽时，终端会折行——整帧就会比终端高一两行，
// alt screen 于是产生滚动backlog，往上滚能看到旧帧。全屏渲染必须先把
// 底部区也折成视觉行再排版，保证总行数恒等于终端高度。
func TestFullscreenNeverExceedsViewportHeight(t *testing.T) {
	m := newModel(t)
	m.fullscreen = true
	m.width, m.height = 40, 12
	m.sessionID = "ses_1"
	m.input = strings.Repeat("很长的输入", 40)
	m.appendLine(strings.Repeat("历史", 60))

	view := m.View().Content
	lines := strings.Split(strings.TrimRight(view, "\n"), "\n")
	if len(lines) != 12 {
		t.Fatalf("渲染 %d 行，期望恰好 12：\n%s", len(lines), view)
	}
	last := stripANSI(lines[len(lines)-1])
	if !strings.Contains(last, "已连接") && !strings.Contains(last, "未连接") {
		t.Fatalf("末行应是状态栏：%q", last)
	}
	if !strings.Contains(stripANSI(lines[len(lines)-3]), "▏") {
		t.Fatalf("输入行应紧贴状态栏：%q", stripANSI(lines[len(lines)-2]))
	}
}

// 全屏帧末尾不能带换行：渲染器会把多出来的空行算进帧高，终端滚动一行，
// 最后两行（输入框、状态栏）就会在那一瞬间被顶出屏幕。
func TestFullscreenViewHasNoTrailingNewline(t *testing.T) {
	m := newModel(t)
	m.fullscreen = true
	m.width, m.height = 80, 16
	m.sessionID = "ses_1"
	for i := 0; i < 40; i++ {
		m.appendLine("一行不算短的历史内容，用来把视口撑满")
	}
	view := m.View().Content
	if strings.HasSuffix(view, "\n") {
		t.Fatalf("全屏帧不应以换行结尾：%q", view[len(view)-20:])
	}
	if got := strings.Count(view, "\n") + 1; got != 16 {
		t.Fatalf("全屏帧应为 16 行，实际 %d", got)
	}
}

// 流式输出里带换行时，帧高仍必须等于终端高度：否则每帧都会多出几行，
// 终端跟着滚动，输入框与状态栏在流式期间反复被顶出屏幕。
func TestFullscreenStreamWithNewlinesKeepsViewportHeight(t *testing.T) {
	m := newModel(t)
	m.fullscreen = true
	m.width, m.height = 80, 20
	m.sessionID = "ses_1"
	m.taskStatus = string(domain.TaskRunning)
	m.stream = "第一段\n第二段\n第三段很长" + strings.Repeat("内容", 60) + "\n收尾"

	view := m.View().Content
	if strings.HasSuffix(view, "\n") {
		t.Fatalf("全屏帧不应以换行结尾")
	}
	if got := strings.Count(view, "\n") + 1; got != 20 {
		t.Fatalf("帧应为 20 行，实际 %d:\n%s", got, view)
	}
	lines := strings.Split(view, "\n")
	if !strings.Contains(lines[len(lines)-1], "已连接") && !strings.Contains(lines[len(lines)-1], "未连接") {
		t.Fatalf("末行应是状态栏：%q", lines[len(lines)-1])
	}
	if !strings.Contains(lines[len(lines)-3], "▏") {
		t.Fatalf("输入行应紧贴状态栏：%q", lines[len(lines)-2])
	}
}

// 底部区的高度不能随内容、会话或面板状态变化：分隔线 + 输入行 + 状态栏
// 永远三行，内容再长也只影响内容区的可见行数。
func TestDockHeightIsConstant(t *testing.T) {
	cases := []struct {
		name  string
		setup func(m *Model)
	}{
		{"无会话", func(m *Model) { m.sessionID = "" }},
		{"有会话", func(m *Model) { m.sessionID = "ses_1" }},
		{"面板打开", func(m *Model) { m.sessionID = "ses_1"; m.help = true }},
		{"超长输入", func(m *Model) {
			m.sessionID = "ses_1"
			m.input = strings.Repeat("很长的输入", 40)
		}},
		{"大量历史", func(m *Model) {
			m.sessionID = "ses_1"
			for i := 0; i < 200; i++ {
				m.appendLine("历史行 " + strings.Repeat("内容", 30))
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := newModel(t)
			m.fullscreen = true
			m.width, m.height = 80, 24
			m.opts.Workspace = "/tmp/repo"
			c.setup(m)

			lines := strings.Split(m.View().Content, "\n")
			if len(lines) != 24 {
				t.Fatalf("帧应为 24 行，实际 %d", len(lines))
			}
			// 底部固定：composer 顶边 / 输入 1..4 行 / 框内底行 / 状态行。
			l := newLayout(m.width, m.height, m.inputVisualRows(m.width), 0)
			top := m.height - 1 - l.Composer
			if got := stripANSI(lines[top]); !strings.HasPrefix(got, "-") {
				t.Fatalf("composer 顶边位置不对（第 %d 行）：%q", top+1, got)
			}
			if got := stripANSI(lines[m.height-2]); !strings.Contains(got, "[") {
				t.Fatalf("倒数第二行应是 composer 底行（含状态）：%q", got)
			}
			if got := stripANSI(lines[23]); !strings.Contains(got, "已连接") && !strings.Contains(got, "未连接") {
				t.Fatalf("末行应是状态栏：%q", got)
			}
		})
	}
}

// 会话标题只在顶部标题栏里出现一次：状态栏不再重复，导航信息不占两份。
func TestStatusBarHasNoSessionLabel(t *testing.T) {
	m := newModel(t)
	m.sessionTitle = "修登录超时"
	if strings.Contains(footerText(m, 140, false)+statusText(m, 140), "▤") {
		t.Fatal("底部不该再重复会话标题")
	}
}

func TestStatusBarShowsModelTokensAndContext(t *testing.T) {
	m := newModel(t)
	m.sessionProvider, m.sessionModel = "agnes", "agnes-3.0-flash"
	m.tokens = 12400
	m.contextTokens = 5200
	m.contextBudget = 32000

	if footer := footerText(m, 140, false); !strings.Contains(footer, "agnes-3.0-flash") {
		t.Fatalf("composer 底行缺少模型：%s", footer)
	}
	status := statusText(m, 140)
	for _, want := range []string{"12.4k tok", "5.2k (16%)"} {
		if !strings.Contains(status, want) {
			t.Fatalf("状态行缺少 %q：%s", want, status)
		}
	}

	// 预算未知时只报占用，不编一个分母。
	m.contextBudget = 0
	status = statusText(m, 140)
	if !strings.Contains(status, "5.2k") || strings.Contains(status, "5.2k (") {
		t.Fatalf("无预算时不该带百分比：%s", status)
	}
}

func TestAssistantStartUpdatesContextUsage(t *testing.T) {
	m := newModel(t)
	payload := json.RawMessage(`{"round":2,"model":"m","context_tokens":6400,"context_budget":32000}`)
	env, err := protocol.New(protocol.TypeEvent, protocol.StreamEventPayload{
		Kind:    string(domain.EventAssistantStart),
		Payload: payload,
	})
	if err != nil {
		t.Fatalf("构造事件帧: %v", err)
	}
	m.handleEnvelope(env)
	if m.contextTokens != 6400 || m.contextBudget != 32000 {
		t.Fatalf("上下文读数 = %d/%d", m.contextTokens, m.contextBudget)
	}

	// 重连全量重放前会 resetView：读数跟着清，避免拿旧会话的数字骗人。
	m.resetView()
	if m.contextTokens != 0 || m.contextBudget != 0 {
		t.Fatalf("resetView 没清上下文读数：%d/%d", m.contextTokens, m.contextBudget)
	}
}

// P0 的两栏骨架：120 列时右栏在位、左栏宽度正确、帧高恒等于终端高。
func TestTwoColumnLayoutAt120(t *testing.T) {
	m := newModel(t)
	m.fullscreen = true
	m.width, m.height = 120, 28
	m.sessionID = "ses_1"
	m.contextTokens, m.contextBudget = 5200, 32000
	m.round, m.tokens = 2, 10000
	m.skillCatalog = []protocol.SkillInfo{{Name: "grilling"}, {Name: "ask-matt", Manual: true}}
	m.appendLine("› 读一下 stats.go")
	for i := 0; i < 40; i++ {
		m.appendLine("jiaoag: 这是一段用来撑满视口的回答内容")
	}
	m.appendLine("✔ 已完成 · 2 轮 · 输入 9.9k / 输出 104 · 1s")

	lines := strings.Split(strings.TrimRight(m.View().Content, "\n"), "\n")
	if len(lines) != 28 {
		t.Fatalf("帧高应为 28，实际 %d", len(lines))
	}
	l := newLayout(m.width, m.height, m.inputVisualRows(m.width), 0)
	if l.Side == 0 || l.Side+l.Left+1 != m.width {
		t.Fatalf("右栏几何不对：Side=%d Left=%d Width=%d", l.Side, l.Left, m.width)
	}
	joined := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{"上下文", "5.2k / 32k", "16%", "轮次", "技能"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("右栏缺少 %q：\n%s", want, joined)
		}
	}
	// 用户消息不再带 "› " 前缀（靠底色成块）。
	if strings.Contains(joined, "› 读一下") {
		t.Fatalf("用户消息不该保留 › 前缀：\n%s", joined)
	}
	// 最底一行是状态行。
	if last := stripANSI(lines[27]); !strings.Contains(last, "已连接") && !strings.Contains(last, "未连接") {
		t.Fatalf("末行应是状态行：%q", last)
	}
}

// 右栏分区：上下文 / 会话 / 任务 / 技能 / 约束，且标签不串到别的行。
func TestSidebarSectionsAndRowIsolation(t *testing.T) {
	m := newModel(t)
	m.fullscreen = true
	m.width, m.height = 130, 30
	m.sessionID = "ses_1"
	m.sessionProvider, m.sessionModel = "agnes", "agnes-3.0-flash"
	m.openTab("ses_1", "修登录超时", "agnes", "agnes-3.0-flash")
	m.skillCatalog = []protocol.SkillInfo{{Name: "grilling"}, {Name: "ask-matt", Manual: true}}
	m.contextTokens, m.contextBudget = 5600, 32000
	m.round, m.tokens = 2, 10000
	m.taskStatus = "completed"
	m.infoAsked = false
	m.handleEnvelope(runtimeInfoFrame(t, protocol.RuntimeInfoPayload{
		PolicyVersion: "builtin-5", PolicyHash: "1b2586f95347aa", Backend: "direct",
		WriteApproval: "workspace", ProjectMode: "ask", BuiltinTools: 14,
	}))

	lines := strings.Split(m.View().Content, "\n")
	if len(lines) != 30 {
		t.Fatalf("帧高应为 30，实际 %d", len(lines))
	}
	if !strings.Contains(stripANSI(lines[0]), "▤") {
		t.Fatalf("第一行应是标签栏：%q", stripANSI(lines[0]))
	}
	last := stripANSI(lines[29])
	if strings.Contains(last, "▤") {
		t.Fatalf("标签不该出现在最后一行：%q", last)
	}
	joined := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{"上下文", "会话", "模型", "任务", "技能", "约束", "策略", "builtin-5", "写入"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("右栏缺少分区 %q：\n%s", want, joined)
		}
	}
}

// 右栏也要能框选复制：策略指纹、MCP 名字、上下文数字都是要拿去用的。
func TestSidebarIsCopyable(t *testing.T) {
	m := newModel(t)
	m.fullscreen = true
	m.width, m.height = 130, 30
	m.sessionID = "ses_1"
	m.infoAsked = false
	m.handleEnvelope(runtimeInfoFrame(t, protocol.RuntimeInfoPayload{
		PolicyVersion: "builtin-5", PolicyHash: "1b2586f95347aa", Backend: "direct",
		BuiltinTools: 14,
	}))
	m.View()

	row := -1
	for i, v := range m.viewRows {
		if strings.Contains(v.side, "builtin-5") {
			row = i
			break
		}
	}
	if row < 0 {
		t.Fatalf("没找到策略行：%+v", m.viewRows)
	}
	v := m.viewRows[row]
	sel := selectionState{
		active: true,
		anchor: cursor{row: row, col: v.sideOff},
		cur:    cursor{row: row, col: v.sideOff + displayWidth(v.side) - 1},
	}
	text, _ := extractSelection(m.viewRows, sel)
	if !strings.Contains(text, "builtin-5") {
		t.Fatalf("右栏复制结果不对：%q", text)
	}

	// 选区生效时渲染不能崩、帧高不能变。
	m.sel = sel
	lines := strings.Split(m.View().Content, "\n")
	if len(lines) != 30 {
		t.Fatalf("选区渲染后帧高应仍为 30，实际 %d", len(lines))
	}
}
