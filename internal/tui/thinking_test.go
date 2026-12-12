package tui

import (
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/protocol"
)

func TestThinkingDeltaAccumulates(t *testing.T) {
	m := newModel(t)
	m.handleEnvelope(eventEnvelope(t, 0, domain.EventAssistantThinkingDelta,
		domain.AssistantThinkingDeltaPayload{Text: "先看"}))
	m.handleEnvelope(eventEnvelope(t, 0, domain.EventAssistantThinkingDelta,
		domain.AssistantThinkingDeltaPayload{Text: "再看"}))
	if m.thought != "先看再看" {
		t.Fatalf("思考增量未累加: %q", m.thought)
	}
	// 短文在窗口态下直接铺开，流式期间就能看到。
	if view := m.View().Content; !strings.Contains(view, "先看再看") {
		t.Fatalf("流式思考应可见\n%s", view)
	}
}

// 长思考默认只占 8 行，余下的靠 ctrl+t 展开；否则一段长思考会把整屏吃掉。
func TestThinkingWindowLimitsLongThought(t *testing.T) {
	m := newModel(t)
	long := strings.Join([]string{
		"行1", "行2", "行3", "行4", "行5", "行6",
		"行7", "行8", "行9", "行10", "行11", "行12",
	}, "\n")
	m.handleEnvelope(eventEnvelope(t, 0, domain.EventAssistantThinkingDelta,
		domain.AssistantThinkingDeltaPayload{Text: long}))
	m.handleEnvelope(eventEnvelope(t, 0, domain.EventAssistantDelta,
		domain.AssistantDeltaPayload{Text: "答"}))

	view := m.View().Content
	for _, want := range []string{"共 12 行", "显示前 8 行", "行1", "行8"} {
		if !strings.Contains(view, want) {
			t.Errorf("窗口态缺少 %q\n%s", want, view)
		}
	}
	if strings.Contains(view, "行9") {
		t.Fatalf("窗口态不该显示第 9 行以后\n%s", view)
	}
}

func TestCtrlTCyclesThinkingStates(t *testing.T) {
	m := newModel(t)
	long := strings.Join([]string{
		"行1", "行2", "行3", "行4", "行5", "行6",
		"行7", "行8", "行9", "行10", "行11", "行12",
	}, "\n")
	m.handleEnvelope(eventEnvelope(t, 0, domain.EventAssistantThinkingDelta,
		domain.AssistantThinkingDeltaPayload{Text: long}))
	m.handleEnvelope(eventEnvelope(t, 0, domain.EventAssistantDelta,
		domain.AssistantDeltaPayload{Text: "答"}))

	// 窗口 → 全文
	m.Update(keyMsg("ctrl+t"))
	view := m.View().Content
	if !strings.Contains(view, "行12") || !strings.Contains(view, "收起") {
		t.Fatalf("第一次 ctrl+t 应展开全文\n%s", view)
	}

	// 全文 → 折叠成一行
	m.Update(keyMsg("ctrl+t"))
	view = m.View().Content
	if strings.Contains(view, "行1") {
		t.Fatalf("第二次 ctrl+t 应折叠成一行\n%s", view)
	}
	if !strings.Contains(view, "ctrl+t 展开）") {
		t.Fatalf("折叠态应有展开提示\n%s", view)
	}

	// 折叠 → 回到窗口
	m.Update(keyMsg("ctrl+t"))
	view = m.View().Content
	if !strings.Contains(view, "显示前 8 行") || strings.Contains(view, "行9") {
		t.Fatalf("第三次 ctrl+t 应回到 8 行窗口\n%s", view)
	}
}

// 落库的思考事件在回放时到达：它替换当前内容，并把上一个折叠成摘要行。
func TestPersistedThinkingFlushesPrevious(t *testing.T) {
	m := newModel(t)
	m.handleEnvelope(eventEnvelope(t, 1, domain.EventAssistantThinking,
		domain.AssistantThinkingPayload{Round: 1, Text: "第一轮思考"}))
	m.handleEnvelope(eventEnvelope(t, 2, domain.EventAssistantThinking,
		domain.AssistantThinkingPayload{Round: 2, Text: "第二轮思考"}))

	if m.thought != "第二轮思考" || m.thoughtRound != 2 {
		t.Fatalf("当前思考应为第二轮: %q #%d", m.thought, m.thoughtRound)
	}
	joined := strings.Join(m.dialog, "\n")
	if !strings.Contains(joined, "⋯ 思考 #1（5 字）") {
		t.Fatalf("上一轮应折成摘要行\n%s", joined)
	}
	// 短文在窗口态下直接铺开：回放也要能看到它，而不是一片空白。
	if view := m.View().Content; !strings.Contains(view, "第二轮思考") {
		t.Fatalf("窗口态应显示短文全文\n%s", view)
	}
}

func TestAssistantStartClearsThinking(t *testing.T) {
	m := newModel(t)
	m.handleEnvelope(eventEnvelope(t, 1, domain.EventAssistantThinking,
		domain.AssistantThinkingPayload{Round: 1, Text: "旧思考"}))
	m.handleEnvelope(eventEnvelope(t, 2, domain.EventAssistantStart,
		domain.AssistantStartPayload{Round: 2}))

	if m.thought != "" {
		t.Fatalf("新一轮开始应清空思考: %q", m.thought)
	}
	if !strings.Contains(strings.Join(m.dialog, "\n"), "⋯ 思考 #1（3 字）") {
		t.Fatalf("旧思考应折成摘要\n%s", strings.Join(m.dialog, "\n"))
	}
}

func TestResetViewClearsThinking(t *testing.T) {
	m := newModel(t)
	m.thoughtMode = thoughtAll
	m.handleEnvelope(eventEnvelope(t, 0, domain.EventAssistantThinkingDelta,
		domain.AssistantThinkingDeltaPayload{Text: "想"}))
	m.resetView()
	if m.thought != "" || m.thoughtFinal || m.thoughtMode != thoughtWindow {
		t.Fatalf("resetView 应清空思考状态并回到窗口态: %q %v %d",
			m.thought, m.thoughtFinal, m.thoughtMode)
	}
}

var _ = protocol.TypeEvent
