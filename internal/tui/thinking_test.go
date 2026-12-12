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
	// 思考期间仍然展开显示，正文没开始。
	if view := m.View().Content; !strings.Contains(view, "先看再看") {
		t.Fatalf("流式思考应可见\n%s", view)
	}
}

func TestTextDeltaCollapsesThinking(t *testing.T) {
	m := newModel(t)
	m.handleEnvelope(eventEnvelope(t, 0, domain.EventAssistantThinkingDelta,
		domain.AssistantThinkingDeltaPayload{Text: "一二三四五"}))
	m.handleEnvelope(eventEnvelope(t, 0, domain.EventAssistantDelta,
		domain.AssistantDeltaPayload{Text: "答"}))

	if !m.thoughtFinal {
		t.Fatal("正文开始后思考应折叠")
	}
	view := m.View().Content
	if strings.Contains(view, "一二三四五") {
		t.Fatalf("折叠后不该显示全文\n%s", view)
	}
	if !strings.Contains(view, "思考（5 字，ctrl+t 展开）") {
		t.Fatalf("缺少折叠提示\n%s", view)
	}
}

func TestCtrlTTogglesThinking(t *testing.T) {
	m := newModel(t)
	m.handleEnvelope(eventEnvelope(t, 0, domain.EventAssistantThinkingDelta,
		domain.AssistantThinkingDeltaPayload{Text: "展开我"}))
	m.handleEnvelope(eventEnvelope(t, 0, domain.EventAssistantDelta,
		domain.AssistantDeltaPayload{Text: "答"}))

	m.Update(keyMsg("ctrl+t"))
	if view := m.View().Content; !strings.Contains(view, "展开我") {
		t.Fatalf("ctrl+t 应展开全文\n%s", view)
	}
	m.Update(keyMsg("ctrl+t"))
	if view := m.View().Content; strings.Contains(view, "展开我") {
		t.Fatalf("再次 ctrl+t 应折回\n%s", view)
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
	// 落库的思考代表这一轮已经想完了：默认折叠，ctrl+t 可以展开。
	view := m.View().Content
	if strings.Contains(view, "第二轮思考") {
		t.Fatalf("落库思考默认应折叠\n%s", view)
	}
	if !strings.Contains(view, "思考（5 字，ctrl+t 展开）") {
		t.Fatalf("缺少折叠提示\n%s", view)
	}
	m.Update(keyMsg("ctrl+t"))
	if open := m.View().Content; !strings.Contains(open, "第二轮思考") {
		t.Fatalf("ctrl+t 应展开最近一轮\n%s", open)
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
	m.handleEnvelope(eventEnvelope(t, 0, domain.EventAssistantThinkingDelta,
		domain.AssistantThinkingDeltaPayload{Text: "想"}))
	m.resetView()
	if m.thought != "" || m.thoughtFinal || m.thoughtOpen {
		t.Fatalf("resetView 应清空思考状态: %+v", m.thought)
	}
}

var _ = protocol.TypeEvent
