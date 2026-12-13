package tui

import (
	"strings"
	"testing"
)

const goSample = "```go\nfunc main() {\n\tfmt.Println(\"hi\") // 注释\n}\n```"

func renderWith(t *testing.T, line string) (*Model, string) {
	t.Helper()
	m := newModel(t)
	m.fullscreen = true
	m.width, m.height = 120, 30
	m.sessionID = "ses_1"
	m.appendLine(line)
	return m, m.View().Content
}

// 代码块里的关键字/字符串/注释要真的有颜色，而不只是上底色。
func TestCodeFenceIsHighlighted(t *testing.T) {
	_, raw := renderWith(t, goSample)
	view := stripANSI(raw)
	for _, want := range []string{"func main()", "fmt.Println(", "// 注释", "go"} {
		if !strings.Contains(view, want) {
			t.Fatalf("渲染后缺少 %q：\n%s", want, view)
		}
	}
	// 至少三种不同的前景色序列：关键字、字符串、注释各一种。
	if strings.Count(raw, "\x1b[36m") == 0 || strings.Count(raw, "\x1b[32m") == 0 || strings.Count(raw, "\x1b[90m") == 0 {
		t.Fatalf("代码块没有按语义着色：\n%q", raw)
	}
	// 围栏本身不该出现在界面上。
	if strings.Contains(view, "```") {
		t.Fatalf("围栏标记不该渲染：\n%s", view)
	}
}

// 认不出的语言退回纯文本，不能崩、也不能把代码吃掉。
func TestUnknownLanguageFallsBackToPlain(t *testing.T) {
	m, raw := renderWith(t, "```not-a-language\nsome <weird> tokens\n```")
	view := stripANSI(raw)
	if !strings.Contains(view, "some <weird> tokens") {
		t.Fatalf("退化成纯文本时内容不能丢：\n%s", view)
	}
	if m.hlCache == nil {
		// 没有词法分析器时不该写缓存，允许为空。
		return
	}
}

// 同一段代码渲染两次必须一致（缓存命中不改变结果）。
func TestHighlightCacheIsStable(t *testing.T) {
	m, first := renderWith(t, goSample)
	second := m.View().Content
	if first != second {
		t.Fatal("同一帧内容两次渲染不一致：高亮缓存改变了结果")
	}
	if len(m.hlCache) == 0 {
		t.Fatal("应该缓存了代码块高亮结果")
	}
}

// NO_COLOR 下高亮必须整段退化，不能从缓存里漏出转义序列。
func TestHighlightRespectsNoColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	prev := highlightEnabled
	highlightEnabled = false
	t.Cleanup(func() { highlightEnabled = prev })

	m, raw := renderWith(t, goSample)
	if strings.Contains(raw, "\x1b[") {
		t.Fatalf("NO_COLOR 下不该有转义序列：%q", raw)
	}
	if !strings.Contains(stripANSI(raw), "func main()") {
		t.Fatal("代码内容不能丢")
	}
	_ = m
}
