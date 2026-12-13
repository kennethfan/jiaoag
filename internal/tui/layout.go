package tui

// 帧几何。所有区域尺寸都从这里出，避免再出现「某一处自己减行数」。
//
// 两栏布局：左栏放对话、composer 与状态行；右栏（≥120 列）常驻 agent 自身
// 的信息——上下文占用、用量、MCP 状态、技能与队列。右栏不是浮层：它一直
// 在，所以在审批时也能看见「这次写入会不会改变上下文占用」。
type layout struct {
	Width  int
	Height int
	// Rail 是顶部标签栏高度：单会话画标题，多会话画标签。恒为 1。
	Rail int
	// Side 是右栏宽度，0 表示不显示（窄屏）。
	Side int
	// Left 是左栏宽度；两栏之间有 1 列分隔，归右栏。
	Left int
	// Gap 是内容与 composer 之间的留白（面板打开时取消，把空间还给面板）。
	Gap int
	// Composer 是 composer 的行数：顶边 + 输入 1..4 行 + 框内底行。
	Composer int
	// Status 是底部状态行高度，恒为 1。
	Status int
	// Modal 是面板额外占用的空行（面板与内容之间）。
	Modal int
	// Panel 是面板正文高度，0 表示没有面板。
	Panel int
}

const (
	// sideMinWidth 是显示右栏的最小终端宽度。再窄就只剩吵架的份。
	sideMinWidth = 120
	sideMinCols  = 26
	sideMaxCols  = 40
	// composerInputMin/Max 是输入区的行数范围。
	composerInputMin = 1
	composerInputMax = 4
	// panelMinContent 保证面板打开时内容区仍看得见最近一轮——
	// 审批时要能看见「在批哪一段」，所以面板不能把内容吃干净。
	panelMinContent = 6
	panelMinHeight  = 8
)

// newLayout 计算一帧的几何。inputRows 是输入区行数（1..4）。
func newLayout(width, height, inputRows int, panelH int) layout {
	if width <= 0 {
		width = 100
	}
	if height <= 0 {
		height = 30
	}
	l := layout{
		Width:  width,
		Height: height,
		Rail:   1,
		Status: 1,
	}
	if width >= sideMinWidth {
		// 约占四分之一宽：五分之一时上下文数字与 MCP 名字会被截得看不全。
		l.Side = clampInt(width/4, sideMinCols, sideMaxCols)
	}
	l.Left = width - l.Side
	if l.Side > 0 {
		l.Left-- // 两栏之间的分隔列
	}
	if inputRows < composerInputMin {
		inputRows = composerInputMin
	}
	if inputRows > composerInputMax {
		inputRows = composerInputMax
	}
	l.Composer = 2 + inputRows
	l.Gap = 1
	l.Modal = 0
	if panelH > 0 {
		l.Gap = 0
		l.Modal = 1
		// 面板高度受内容区保留量约束：至少留 panelMinContent 行。
		limit := height - l.Rail - l.Composer - l.Status - l.Modal - panelMinContent
		if limit > panelH {
			limit = panelH
		}
		if limit < panelMinHeight {
			limit = panelMinHeight
		}
		l.Panel = limit
	}
	return l
}

// Content 是对话内容区可用的行数。
//
// 这是全帧唯一的减法：任何新增的固定行都必须先进 layout，否则会出现
// 「帧比终端高一两行」——alt screen 因此产生滚动积压，底部区被顶走。
func (l layout) Content() int {
	avail := l.Height - l.Rail - l.Gap - l.Composer - l.Status - l.Modal - l.Panel
	if avail < 1 {
		avail = 1
	}
	return avail
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
