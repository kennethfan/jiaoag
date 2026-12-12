package agent_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/llm"
)

// 一轮里既有思考又有正文：思考进临时帧 + 一条持久事件，正文照旧。
func TestThinkingIsStreamedAndPersisted(t *testing.T) {
	provider := &scriptedProvider{scripts: []streamScript{{
		chunks: []llm.Chunk{
			{ThinkingDelta: "先看看"},
			{ThinkingDelta: "再决定"},
			{TextDelta: "好的"},
			{TextDelta: "。"},
			{Done: true, StopReason: llm.StopEnd},
		},
	}}}
	rec := &fakeRecorder{}
	ag, task := newTestAgent(t, provider, rec, 4)

	if err := ag.Run(context.Background(), task); err != nil {
		t.Fatalf("Run: %v", err)
	}

	var thinking string
	var raw json.RawMessage
	for _, ev := range rec.events {
		if ev.Type == domain.EventAssistantThinking {
			var p domain.AssistantThinkingPayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				t.Fatalf("思考事件载荷: %v", err)
			}
			thinking = p.Text
			raw = ev.Payload
			if p.Round != 1 {
				t.Errorf("轮次应为 1，实际 %d", p.Round)
			}
			if p.Chars != 6 {
				t.Errorf("字数应为 6，实际 %d", p.Chars)
			}
		}
	}
	if thinking != "先看看再决定" {
		t.Fatalf("思考全文不对: %q（%s）", thinking, raw)
	}

	// 流式帧：思考与正文各走各的，不能混在一起。
	var deltas, thinkingDeltas strings.Builder
	for _, ev := range rec.deltas {
		switch ev.Type {
		case domain.EventAssistantDelta:
			var p domain.AssistantDeltaPayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				t.Fatalf("正文增量载荷: %v", err)
			}
			deltas.WriteString(p.Text)
		case domain.EventAssistantThinkingDelta:
			var p domain.AssistantThinkingDeltaPayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				t.Fatalf("思考增量载荷: %v", err)
			}
			thinkingDeltas.WriteString(p.Text)
		}
	}
	if thinkingDeltas.String() != "先看看再决定" {
		t.Fatalf("思考增量不对: %q", thinkingDeltas.String())
	}
	if deltas.String() != "好的。" {
		t.Fatalf("正文增量不对: %q", deltas.String())
	}
	if ev := lastAssistantMessage(t, rec); !strings.Contains(ev.Text, "好的。") {
		t.Fatalf("assistant.message 应只含正文: %+v", ev)
	}
}

// 没有思考时不该凭空写一条空事件。
func TestNoThinkingEventWhenModelSilent(t *testing.T) {
	provider := &scriptedProvider{scripts: []streamScript{{
		chunks: []llm.Chunk{{TextDelta: "直接回答"}, {Done: true, StopReason: llm.StopEnd}},
	}}}
	rec := &fakeRecorder{}
	ag, task := newTestAgent(t, provider, rec, 4)
	if err := ag.Run(context.Background(), task); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, ev := range rec.events {
		if ev.Type == domain.EventAssistantThinking {
			t.Fatal("没有思考内容时不该写事件")
		}
	}
}

func lastAssistantMessage(t *testing.T, rec *fakeRecorder) domain.AssistantMessagePayload {
	t.Helper()
	var out domain.AssistantMessagePayload
	for _, ev := range rec.events {
		if ev.Type == domain.EventAssistantMessage {
			if err := json.Unmarshal(ev.Payload, &out); err != nil {
				t.Fatalf("assistant.message 载荷: %v", err)
			}
		}
	}
	return out
}
