// 本文件是 TUI 的样式层：语义色、宽度与截断。
//
// 刻意不引入 lipgloss：整个界面只用 SGR 序列就能表达，多一个依赖换来的只是
// 更漂亮的 API，而宽度计算（东亚字符占两列）本来也要自己写。样式只在渲染时
// 施加，m.dialog 里存的始终是纯文本——测试与日志不该依赖转义序列。
package tui

import (
	"os"
	"strings"
	"unicode"
	"unicode/utf8"
)

// style 是语义色。界面上每个颜色都对应一种含义，不做装饰性用色：
// 同一个动作在对话区、面板、状态栏里永远是同一个颜色。
type style int

const (
	stylePlain style = iota
	styleStrong
	styleAccent
	styleOK
	styleWarn
	styleErr
	styleMuted
	styleFaint
	styleAdd
	styleDel
)

// sgr 是样式到 ANSI 序列的映射。用 8 色基色而不是 256 色：终端主题各异，
// 基色在任何配色下都能保持对比度；需要更细的层次时用加粗而不是换色。
var sgr = map[style]string{
	styleStrong: "\x1b[1m",
	styleAccent: "\x1b[36m",
	styleOK:     "\x1b[32m",
	styleWarn:   "\x1b[33m",
	styleErr:    "\x1b[31m",
	styleMuted:  "\x1b[90m",
	styleFaint:  "\x1b[2m",
	styleAdd:    "\x1b[32m",
	styleDel:    "\x1b[31m",
}

const sgrReset = "\x1b[0m"

// 背景档位。层级靠底色而不是横线：canvas 不画底（跟随终端主题），surface 给
// 用户消息块与代码块，surfaceAlt 给行内代码与选中行。256 色以下的终端不画底
// ——16 色底会盖掉前景对比，宁可退回纯文本。
const (
	bgSurface    = "\x1b[48;5;234m"
	bgSurfaceAlt = "\x1b[48;5;236m"
)

// styler 决定是否真的产生转义序列。关闭时所有 paint 都是恒等变换，
// 布局与文本内容完全不变——这是 NO_COLOR 能安全降级的前提。
type styler struct {
	enabled bool
	// canBG 表示终端支持 256 色，可以安全地画底色块。
	canBG bool
}

// newStyler 读取 NO_COLOR 与 TERM。按 no-color.org 的约定，只要变量存在
// （哪怕为空串以外的任何值）就关闭颜色；TERM=dumb 同样关闭。
func newStyler() styler {
	if _, set := os.LookupEnv("NO_COLOR"); set {
		highlightEnabled = false
		return styler{}
	}
	if os.Getenv("TERM") == "dumb" {
		highlightEnabled = false
		return styler{}
	}
	// 高亮缓存里存的字符串带不带转义序列，取决于颜色是否开启；两处必须同步，
	// 否则关掉颜色会从缓存里漏出转义序列。
	highlightEnabled = true
	term := os.Getenv("TERM")
	return styler{
		enabled: true,
		canBG:   strings.Contains(term, "256color") || os.Getenv("COLORTERM") != "",
	}
}

func (s styler) paint(kind style, text string) string {
	if !s.enabled || kind == stylePlain || text == "" {
		return text
	}
	seq, ok := sgr[kind]
	if !ok {
		return text
	}
	return seq + text + sgrReset
}

// stylizeLine 按行首标记给对话行上色。
//
// 用前缀判定而不是在写入时打标：历史行已经在 m.dialog 里，按语义前缀着色
// 不需要改动事件的写入路径，也保证回放出来的历史与新行样式一致。
// zebraBG 是斑马纹的浅底色（256 色索引 236，深灰）。
//
// 只在对话块上按块交替使用：整屏每行交替会读成打字机色带。
const zebraBG = "\x1b[48;5;236m"

// shade 给一行铺上斑马底色，并补空格到整行宽度。
//
// 必须铺满：不补空格时右侧会露出参差的锯齿块，比没有底色更难看。行内已有
// 的前景色会在 reset 处把底色一起清掉，所以每个 reset 后面都要重新挂上背景。
func (s styler) shade(line string, on bool, width int) string {
	if !on || !s.enabled {
		return line
	}
	inner := strings.ReplaceAll(line, "\x1b[0m", "\x1b[0m"+zebraBG)
	pad := width - displayWidth(line)
	if pad < 0 {
		pad = 0
	}
	return zebraBG + inner + strings.Repeat(" ", pad) + "\x1b[0m"
}

// band 给一行铺底色并补满宽度。底色必须铺满整行：只铺文字那一段会在右侧
// 留下锯齿块，比没有更难看。
func (s styler) band(line, bg string, width int) string {
	if !s.enabled || !s.canBG || bg == "" {
		return line
	}
	// 行内前景色的 reset 会把底色一起清掉，所以每个 reset 后面都要重新挂上。
	inner := strings.ReplaceAll(line, sgrReset, sgrReset+bg)
	pad := width - displayWidth(line)
	if pad < 0 {
		pad = 0
	}
	return bg + inner + strings.Repeat(" ", pad) + sgrReset
}

// gutter 返回一条"背景着色的空格"。
//
// 竖线刻意不用 │/┃ 这类 box-drawing 字符：它们在部分终端是 ambiguous width，
// 会被当双宽从而多折一行，整帧高度对不上。空格宽度恒为 1 列，任何终端一样。
func (s styler) gutter(bg string) string {
	if !s.enabled || !s.canBG || bg == "" {
		return " "
	}
	return bg + " " + sgrReset
}

// orderedItem 判断行首是否是 "1. " / "12. " 这种有序列表项。
func orderedItem(line string) bool {
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	return i > 0 && i < len(line)-1 && line[i] == '.' && line[i+1] == ' '
}

// inlineMarkdown 渲染行内的 **粗体** 与 `代码`。
//
// 只做这两样：模型回答里最常见、且去掉标记就能显著改善可读性。标题、列表、
// 代码块属于块级结构，要等对话改成结构化块之后再做。
func (s styler) inlineMarkdown(text string) string {
	if !s.enabled || text == "" {
		return text
	}
	var b strings.Builder
	rest := text
	for rest != "" {
		i := strings.Index(rest, "**")
		j := strings.Index(rest, "`")
		switch {
		case i >= 0 && (j < 0 || i < j):
			end := strings.Index(rest[i+2:], "**")
			if end < 0 {
				b.WriteString(rest)
				return b.String()
			}
			b.WriteString(s.paint(stylePlain, rest[:i]))
			b.WriteString(s.paint(styleStrong, rest[i+2:i+2+end]))
			rest = rest[i+2+end+2:]
		case j >= 0:
			end := strings.Index(rest[j+1:], "`")
			if end < 0 {
				b.WriteString(rest)
				return b.String()
			}
			b.WriteString(s.paint(stylePlain, rest[:j]))
			b.WriteString(s.paint(styleMuted, rest[j+1:j+1+end]))
			rest = rest[j+1+end+1:]
		default:
			b.WriteString(rest)
			return b.String()
		}
	}
	return b.String()
}

func (s styler) stylizeLine(line string) string {
	if !s.enabled || line == "" {
		return line
	}
	trimmed := strings.TrimLeft(line, " ")
	indent := line[:len(line)-len(trimmed)]
	switch {
	case strings.HasPrefix(trimmed, "── "):
		// 轮次分隔线：只做视觉切分，不抢注意力。
		return indent + s.paint(styleMuted, trimmed)
	case strings.HasPrefix(trimmed, "› "):
		return indent + s.paint(styleAccent, "› ") + s.paint(styleStrong, trimmed[2:])
	case strings.HasPrefix(trimmed, "jiaoag: "):
		// 角色标签与正文分开：正文里的 **粗体** / `代码` 按 markdown 子集渲染，
		// 否则模型写出来的星号与反引号会原样留在屏幕上。
		return indent + s.paint(styleAccent, "jiaoag") + s.paint(styleMuted, ": ") +
			s.inlineMarkdown(trimmed[len("jiaoag: "):])
	case strings.HasPrefix(trimmed, "你 "):
		return indent + s.paint(styleAccent, "你 ") + trimmed[len("你 "):]
	case strings.HasPrefix(trimmed, "⚙ "):
		// 工具名是这一行里唯一需要看的东西：参数压暗，名字提亮。
		rest := trimmed[len("⚙ "):]
		name, args, _ := strings.Cut(rest, " ")
		out := s.paint(styleMuted, "⚙ ") + s.paint(styleAccent, name)
		if args != "" {
			out += s.paint(styleMuted, " "+args)
		}
		return indent + out
	case strings.HasPrefix(trimmed, "⚙"):
		return indent + s.paint(styleMuted, trimmed)
	case strings.HasPrefix(trimmed, "- "):
		// 无序列表：项目符号压暗，正文走行内 markdown。
		return indent + s.paint(styleMuted, "- ") + s.inlineMarkdown(trimmed[2:])
	case orderedItem(trimmed):
		// 有序列表：序号用强调色，读的时候能一眼看出步骤。
		i := strings.Index(trimmed, ". ")
		return indent + s.paint(styleAccent, trimmed[:i+1]) + " " + s.inlineMarkdown(trimmed[i+2:])
	case strings.HasPrefix(trimmed, "│ "):
		// 命令输出：整体压暗，和对话正文拉开层次。
		return indent + s.paint(styleMuted, trimmed)
	case strings.HasPrefix(trimmed, "↳ "):
		return indent + s.paint(styleMuted, trimmed)
	case strings.HasPrefix(trimmed, "✔ "):
		return indent + s.paint(styleOK, trimmed)
	case strings.HasPrefix(trimmed, "✖ "), strings.HasPrefix(trimmed, "失败："):
		return indent + s.paint(styleErr, trimmed)
	case strings.HasPrefix(trimmed, "⚠ "), strings.HasPrefix(trimmed, "⋯ "):
		return indent + s.paint(styleWarn, trimmed)
	case strings.HasPrefix(trimmed, "— 审批"):
		return indent + s.paint(styleMuted, trimmed)
	case strings.HasPrefix(trimmed, "错误 "):
		return indent + s.paint(styleErr, trimmed)
	case strings.HasPrefix(trimmed, "!"):
		// 本机命令：回显与输出都用 muted，和人机对话区分开。
		return indent + s.paint(styleMuted, trimmed)
	}
	return line
}

// stylizeDiffLine 给 diff 行着色。增删整行上色，比只染首字符更容易扫。
func (s styler) stylizeDiffLine(line string) string {
	if !s.enabled || line == "" {
		return line
	}
	switch {
	case strings.HasPrefix(line, "@@"):
		return s.paint(styleAccent, line)
	case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
		return s.paint(styleMuted, line)
	case strings.HasPrefix(line, "+"):
		return s.paint(styleAdd, line)
	case strings.HasPrefix(line, "-"):
		return s.paint(styleDel, line)
	}
	return line
}

// displayWidth 返回字符串在终端里占的列数：CJK 与全角字符占两列，
// 组合符与零宽字符不占位。ANSI 序列不计入宽度。
func displayWidth(s string) int {
	width := 0
	for _, r := range stripANSI(s) {
		width += runeWidth(r)
	}
	return width
}

// runeWidth 是 displayWidth 的单字符版本。
func runeWidth(r rune) int {
	switch {
	case r == 0:
		return 0
	case unicode.Is(unicode.Mn, r), unicode.Is(unicode.Me, r), r == '\u200b':
		return 0
	case isWide(r):
		return 2
	default:
		return 1
	}
}

// isWide 覆盖东亚宽字符的主要区段。终端实际宽度还受 locale 影响，
// 但界面只需要一个稳定的估算：宁可多算一列，也不要把边框撑破。
func isWide(r rune) bool {
	switch {
	case r >= 0x1100 && r <= 0x115F, // 韩文字母
		r >= 0x2E80 && r <= 0x303E, // CJK 部首、标点
		r >= 0x3041 && r <= 0x33FF, // 假名、CJK 兼容
		r >= 0x3400 && r <= 0x4DBF, // CJK 扩展 A
		r >= 0x4E00 && r <= 0x9FFF, // CJK 基本区
		r >= 0xA000 && r <= 0xA4CF, // 彝文
		r >= 0xAC00 && r <= 0xD7A3, // 韩文音节
		r >= 0xF900 && r <= 0xFAFF, // CJK 兼容汉字
		r >= 0xFE30 && r <= 0xFE6F, // CJK 兼容形式
		r >= 0xFF00 && r <= 0xFF60, // 全角 ASCII
		r >= 0xFFE0 && r <= 0xFFE6,
		r >= 0x1F300 && r <= 0x1F64F, // emoji
		r >= 0x1F900 && r <= 0x1F9FF,
		r >= 0x20000 && r <= 0x3FFFD: // CJK 扩展 B 及以后
		return true
	}
	return false
}

// truncateDisplay 按显示宽度截断并补省略号。宽度不够放下省略号时直接硬截，
// 不留下一个孤零零的「…」。
func truncateDisplay(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if displayWidth(s) <= width {
		return s
	}
	var b strings.Builder
	used := 0
	for _, r := range s {
		w := runeWidth(r)
		if used+w > width-1 {
			break
		}
		b.WriteRune(r)
		used += w
	}
	b.WriteString("…")
	return b.String()
}

// padDisplay 在右侧补空格到指定显示宽度；已经超宽时原样返回。
func padDisplay(s string, width int) string {
	if w := displayWidth(s); w < width {
		return s + strings.Repeat(" ", width-w)
	}
	return s
}

// stripANSI 去掉 SGR 序列。只需要处理 CSI 的 m 结尾形式——界面不产生其他
// 控制序列，做一个通用状态机反而是多余的攻击面。
func stripANSI(s string) string {
	if !strings.Contains(s, "\x1b[") {
		return s
	}
	var b strings.Builder
	skip := false
	for i := 0; i < len(s); i++ {
		if skip {
			if s[i] == 'm' {
				skip = false
			}
			continue
		}
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			skip = true
			i++
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// wrapDisplay 按显示宽度折行。wrapText 按 rune 数切，遇到中文会超宽——
// 面板的宽度约束是列数，不是字符数。
// wrapStyled 按显示宽度折行，但保留 ANSI 转义序列（不把它拆到两行里，
// 也不把转义字节算进宽度）。上面 wrapDisplay 只适合纯文本。
func wrapStyled(s string, width int) []string {
	if width <= 0 {
		return []string{s}
	}
	var (
		out  []string
		line strings.Builder
		used int
	)
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			j := i + 1
			for j < len(s) && s[j] != 'm' {
				j++
			}
			if j < len(s) {
				j++
			}
			line.WriteString(s[i:j])
			i = j
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		w := runeWidth(r)
		if used+w > width && used > 0 {
			out = append(out, line.String())
			line.Reset()
			used = 0
		}
		line.WriteString(s[i : i+size])
		used += w
		i += size
	}
	out = append(out, line.String())
	if len(out) == 0 {
		out = []string{""}
	}
	return out
}

func wrapDisplay(s string, width int) []string {
	if width <= 0 {
		return []string{s}
	}
	var (
		out  []string
		line strings.Builder
		used int
	)
	for _, r := range s {
		w := runeWidth(r)
		if used+w > width && used > 0 {
			out = append(out, line.String())
			line.Reset()
			used = 0
		}
		line.WriteRune(r)
		used += w
	}
	if line.Len() > 0 {
		out = append(out, line.String())
	}
	if len(out) == 0 {
		out = []string{""}
	}
	return out
}
