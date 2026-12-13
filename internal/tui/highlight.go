package tui

import (
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

// 代码块语法高亮。
//
// 只在渲染时做：m.dialog 里仍是纯文本，回放、日志、复制都不依赖转义序列。
// 高亮结果按「语言 + 代码内容」缓存——View 每帧都会重排整段对话，没有缓存
// 时一段 200 行的代码块会在一秒内被分词几十次。

// hlCacheLimit 是缓存的代码块上限。超过就整体丢弃：代码块是最新写的，
// 旧块很快滑出视口，不值得做 LRU。
const hlCacheLimit = 64

// highlightBlock 把一段代码逐行着色。返回 nil 表示没有可用的词法分析器，
// 调用方应退回纯文本。
func (m *Model) highlightBlock(lang string, lines []string) []string {
	if len(lines) == 0 {
		return nil
	}
	text := strings.Join(lines, "\n")
	if m.hlCache == nil {
		m.hlCache = make(map[string][]string)
	}
	key := lang + "\x00" + text
	if cached, ok := m.hlCache[key]; ok {
		return cached
	}
	out := colorize(lang, lines)
	if out == nil {
		return nil
	}
	if len(m.hlCache) >= hlCacheLimit {
		m.hlCache = make(map[string][]string)
	}
	m.hlCache[key] = out
	return out
}

// colorize 用 chroma 分词并映射到本界面的语义色。
//
// 只映射「读代码时真的有区别」的几类：关键字、字符串、注释、数字、函数与
// 类型名。运算符、标点保持正文色——全彩反而看不清结构。
func colorize(lang string, lines []string) []string {
	text := strings.Join(lines, "\n")
	lexer := lexers.Get(lang)
	if lexer == nil {
		lexer = lexers.Analyse(text)
	}
	if lexer == nil {
		return nil
	}
	lexer = chroma.Coalesce(lexer)
	it, err := lexer.Tokenise(nil, text)
	if err != nil {
		return nil
	}

	out := make([]string, 0, len(lines))
	var b strings.Builder
	flush := func() {
		out = append(out, b.String())
		b.Reset()
	}
	for _, tok := range it.Tokens() {
		style := tokenStyle(tok.Type)
		parts := strings.Split(tok.Value, "\n")
		for i, part := range parts {
			if i > 0 {
				flush()
			}
			if part == "" {
				continue
			}
			b.WriteString(paintStyle(style, part))
		}
	}
	flush()
	for len(out) < len(lines) {
		out = append(out, "")
	}
	if len(out) > len(lines) {
		out = out[:len(lines)]
	}
	return out
}

// tokenStyle 把 chroma 的 token 类别映射到本界面的语义色。
func tokenStyle(t chroma.TokenType) style {
	switch {
	case t == chroma.Comment || t.InCategory(chroma.Comment):
		return styleMuted
	case t.InCategory(chroma.Keyword):
		return styleAccent
	case t.InCategory(chroma.LiteralString):
		return styleOK
	case t.InCategory(chroma.LiteralNumber):
		return styleWarn
	case t == chroma.NameFunction || t == chroma.NameClass || t == chroma.NameBuiltin:
		return styleStrong
	}
	return stylePlain
}

// paintStyle 是 paint 的无 styler 版本：高亮在 styler 之外生成，颜色由渲染
// 时统一决定。NO_COLOR 下 paintStyle 必须退化成恒等变换，否则关掉颜色也
// 会漏出转义序列。
func paintStyle(kind style, text string) string {
	if !highlightEnabled || kind == stylePlain || text == "" {
		return text
	}
	seq, ok := sgr[kind]
	if !ok {
		return text
	}
	return seq + text + sgrReset
}

// highlightEnabled 与 styler.enabled 同步：newStyler 时写入。
//
// 用包级变量是因为 colorize 在缓存构建时就要决定是否带颜色，而它拿不到
// Model；缓存里若混着两套状态，切换 NO_COLOR 后就会串色。
var highlightEnabled = true
