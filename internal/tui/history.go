package tui

import "strings"

// historyLimit 是一次 TUI 进程记住的输入条数。只在内存里，不落盘：
// 它服务的是「刚才那条怎么写的」，跨进程保留反而会把上次的噪音带回来。
const historyLimit = 200

// historyState 是输入行 ↑/↓ 翻阅的游标。
//
// idx == -1 表示没在翻阅；开始翻阅时把输入行现有内容存进 draft，
// 一路 ↓ 回到底部时再还回去，所以「写了半句又去看历史」不会丢草稿。
type historyState struct {
	entries []string
	idx     int
	draft   string
}

func (h *historyState) reset() {
	h.idx = -1
	h.draft = ""
}

// add 记下一条真正提交过的输入。连续重复不重复记。
func (h *historyState) add(text string) {
	text = strings.TrimSpace(text)
	h.reset()
	if text == "" {
		return
	}
	if n := len(h.entries); n > 0 && h.entries[n-1] == text {
		return
	}
	h.entries = append(h.entries, text)
	if len(h.entries) > historyLimit {
		h.entries = h.entries[len(h.entries)-historyLimit:]
	}
}

// prev 往回翻一条；current 是输入行现在的内容，第一次翻时存成草稿。
func (h *historyState) prev(current string) (string, bool) {
	if len(h.entries) == 0 {
		return "", false
	}
	if h.idx < 0 {
		h.draft = current
		h.idx = len(h.entries) - 1
	} else if h.idx > 0 {
		h.idx--
	}
	return h.entries[h.idx], true
}

// next 往前翻一条；越过最新一条时恢复草稿并退出翻阅。
func (h *historyState) next() (string, bool) {
	if h.idx < 0 {
		return "", false
	}
	if h.idx < len(h.entries)-1 {
		h.idx++
		return h.entries[h.idx], true
	}
	draft := h.draft
	h.reset()
	return draft, true
}
