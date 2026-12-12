package tui

import (
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
)

// eventFrameOf 造一条可喂给 handleEvent 的事件帧（与 activity_test 的 feed 同源）。
func feedEvent(t *testing.T, m *Model, kind domain.EventKind, payload any) {
	t.Helper()
	feed(t, m, string(kind), payload)
}

func TestBlankLineBetweenPrompts(t *testing.T) {
	m := newModel(t)
	feedEvent(t, m, domain.EventTaskQueued, domain.TaskQueuedPayload{Prompt: "第一件事"})
	feedEvent(t, m, domain.EventTaskQueued, domain.TaskQueuedPayload{Prompt: "第二件事"})

	want := []string{"› 第一件事", "", "› 第二件事"}
	if len(m.dialog) != len(want) {
		t.Fatalf("对话行数不对: %#v", m.dialog)
	}
	for i := range want {
		if m.dialog[i] != want[i] {
			t.Fatalf("第 %d 行应为 %q，实际 %#v", i, want[i], m.dialog)
		}
	}
}

func TestBlankLineBetweenReplyAndToolOutput(t *testing.T) {
	m := newModel(t)
	feedEvent(t, m, domain.EventTaskQueued, domain.TaskQueuedPayload{Prompt: "读文件"})
	feedEvent(t, m, domain.EventAssistantMessage, domain.AssistantMessagePayload{
		Text: "先看看",
		ToolCalls: []domain.AssistantToolCallPayload{{
			ID: "call_1", Name: "read_file", Args: []byte(`{"path":"a.txt"}`),
		}},
	})
	// 下一轮回复开头要有空行，否则和 ⚙ 行粘在一起。
	feedEvent(t, m, domain.EventAssistantMessage, domain.AssistantMessagePayload{Text: "看完了"})

	joined := strings.Join(m.dialog, "\n")
	if !strings.Contains(joined, "  ⚙ read_file a.txt\n\njiaoag: 看完了") {
		t.Fatalf("回复前应有空行:\n%s", joined)
	}
	// 提问与第一次回复之间也该有边界。
	if !strings.Contains(joined, "› 读文件\n\njiaoag: 先看看") {
		t.Fatalf("提问与回复之间应有空行:\n%s", joined)
	}
}

func TestRoundSeparatorOwnsItsBoundary(t *testing.T) {
	m := newModel(t)
	feedEvent(t, m, domain.EventTaskQueued, domain.TaskQueuedPayload{Prompt: "跑测试"})
	feedEvent(t, m, domain.EventAssistantMessage, domain.AssistantMessagePayload{Text: "开始"})
	feedEvent(t, m, domain.EventRoundStarted, domain.RoundStartedPayload{Round: 2})
	feedEvent(t, m, domain.EventAssistantMessage, domain.AssistantMessagePayload{Text: "第二轮"})

	joined := strings.Join(m.dialog, "\n")
	if !strings.Contains(joined, "jiaoag: 开始\n\n── 第 2 轮 ──\njiaoag: 第二轮") {
		t.Fatalf("分隔线前应空行、后面紧跟回复，不重复空行:\n%s", joined)
	}
}

func TestNoBlankLineAtTheVeryStart(t *testing.T) {
	m := newModel(t)
	feedEvent(t, m, domain.EventAssistantMessage, domain.AssistantMessagePayload{Text: "开场"})
	if m.dialog[0] == "" {
		t.Fatalf("对话第一行不该是空行: %#v", m.dialog)
	}
}
