package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/protocol"
)

// 回放整批到达时，一次 Update 就要把内容全画出来并推进 lastSeq。
func TestEventBatchAppliesInOneUpdate(t *testing.T) {
	m := newModel(t)

	queued, err := json.Marshal(domain.TaskQueuedPayload{Prompt: "问题一"})
	if err != nil {
		t.Fatalf("构造 queued: %v", err)
	}
	reply, err := json.Marshal(domain.AssistantMessagePayload{Round: 1, Text: "回答一"})
	if err != nil {
		t.Fatalf("构造 message: %v", err)
	}

	env, err := protocol.New(protocol.TypeEventBatch, protocol.EventBatchPayload{
		Events: []protocol.StreamEventPayload{
			{Kind: string(domain.EventTaskQueued), TaskID: "tsk_1", Seq: 3, Payload: queued},
			{Kind: string(domain.EventAssistantMessage), TaskID: "tsk_1", Seq: 4, Payload: reply},
		},
	})
	if err != nil {
		t.Fatalf("构造批量帧: %v", err)
	}

	next, _ := m.Update(envelopeMsg{env: env})
	got := next.(*Model)

	joined := strings.Join(got.dialog, "\n")
	for _, want := range []string{"› 问题一", "jiaoag: 回答一"} {
		if !strings.Contains(joined, want) {
			t.Errorf("批量回放缺少 %q\n%s", want, joined)
		}
	}
	if got.lastSeq != 4 {
		t.Fatalf("lastSeq 应推进到批量里最大的 seq，实际 %d", got.lastSeq)
	}
}

// 批量里的条目顺序就是事件顺序：先提问后有回答，不能倒过来。
func TestEventBatchKeepsOrder(t *testing.T) {
	m := newModel(t)

	queued, _ := json.Marshal(domain.TaskQueuedPayload{Prompt: "先问"})
	reply, _ := json.Marshal(domain.AssistantMessagePayload{Round: 1, Text: "后答"})
	env, err := protocol.New(protocol.TypeEventBatch, protocol.EventBatchPayload{
		Events: []protocol.StreamEventPayload{
			{Kind: string(domain.EventTaskQueued), TaskID: "tsk_1", Seq: 1, Payload: queued},
			{Kind: string(domain.EventAssistantMessage), TaskID: "tsk_1", Seq: 2, Payload: reply},
		},
	})
	if err != nil {
		t.Fatalf("构造批量帧: %v", err)
	}

	next, _ := m.Update(envelopeMsg{env: env})
	joined := strings.Join(next.(*Model).dialog, "\n")
	if strings.Index(joined, "先问") > strings.Index(joined, "后答") {
		t.Fatalf("批量应用顺序不对\n%s", joined)
	}
}
