package tui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kennethfan/jiaoag/internal/domain"
)

// feed 把一条事件喂给模型，省掉每个测试重复构造帧。
func feed(t *testing.T, m *Model, kind string, payload any) *Model {
	t.Helper()
	next, _ := m.Update(envelopeMsg{env: eventFrame(t, "ses_1", kind, payload)})
	return next.(*Model)
}

func toolCallPayload(id, name, path string) domain.AssistantMessagePayload {
	args, _ := json.Marshal(map[string]string{"path": path})
	return domain.AssistantMessagePayload{
		Round: 1,
		ToolCalls: []domain.AssistantToolCallPayload{
			{ID: id, Name: name, Args: args},
		},
	}
}

func findLines(m *Model, prefix string) []string {
	var out []string
	for _, raw := range m.dialog {
		// 工具分组会给行首加私有前缀，断言看的是去掉前缀之后的正文。
		_, _, line := splitToolMark(raw)
		if strings.HasPrefix(stripANSI(line), prefix) {
			out = append(out, line)
		}
	}
	return out
}

func TestToolCallAndResultShareOneLine(t *testing.T) {
	m := newModel(t)
	m = feed(t, m, string(domain.EventAssistantMessage), toolCallPayload("call_1", "read_file", "internal/agent/agent.go"))

	if got := m.activity; got != "执行 read_file" {
		t.Fatalf("调用时应显示正在执行，实际 %q", got)
	}
	callLines := findLines(m, "  ⚙")
	if len(callLines) != 1 || !strings.Contains(callLines[0], "read_file internal/agent/agent.go") {
		t.Fatalf("调用行不对: %#v", callLines)
	}

	m = feed(t, m, string(domain.EventToolResult), domain.ToolResultPayload{
		Tool: "read_file", ToolCallID: "call_1", Status: "succeeded", DurationMS: 12,
	})

	callLines = findLines(m, "  ⚙")
	if len(callLines) != 1 {
		t.Fatalf("调用与结果应合并成一行，实际 %d 行: %#v", len(callLines), callLines)
	}
	if !strings.Contains(callLines[0], "✔ 完成（12 ms）") {
		t.Fatalf("结果没并进调用行: %q", callLines[0])
	}
	if lines := findLines(m, "  ↳"); len(lines) != 0 {
		t.Fatalf("不该再出现独立的 ↳ 行: %#v", lines)
	}
	if got := m.activity; got != "等待模型响应" {
		t.Fatalf("结果回来应回到等待模型，实际 %q", got)
	}
}

func TestToolResultWithoutCallStillShows(t *testing.T) {
	m := newModel(t)
	// 重放里只有结果、没有调用事件：不能因为找不到原行就把信息吞掉。
	m = feed(t, m, string(domain.EventToolResult), domain.ToolResultPayload{
		Tool: "grep", ToolCallID: "call_x", Status: "succeeded", DurationMS: 3,
	})
	lines := findLines(m, "  ⚙ grep")
	if len(lines) != 1 || !strings.Contains(lines[0], "完成（3 ms）") {
		t.Fatalf("孤立的结果仍要展示: %#v", m.dialog)
	}
}

func TestToolResultStates(t *testing.T) {
	m := newModel(t)
	m = feed(t, m, string(domain.EventToolResult), domain.ToolResultPayload{
		Tool: "write_file", ToolCallID: "call_2", Status: string(domain.ToolDenied),
	})
	if lines := findLines(m, "  ⚙ write_file"); len(lines) != 1 || !strings.Contains(lines[0], "⊘ 已拒绝") {
		t.Fatalf("拒绝不该显示成出错: %#v", lines)
	}
}

func TestRoundSeparatorStartsAtSecondRound(t *testing.T) {
	m := newModel(t)
	m = feed(t, m, string(domain.EventRoundStarted), domain.RoundStartedPayload{Round: 1})
	if lines := findLines(m, "── 第 1 轮"); len(lines) != 0 {
		t.Fatalf("第一轮不该画分隔线: %#v", lines)
	}
	m = feed(t, m, string(domain.EventRoundStarted), domain.RoundStartedPayload{Round: 2})
	if lines := findLines(m, "── 第 2 轮 ──"); len(lines) != 1 {
		t.Fatalf("第二轮机应画分隔线: %#v", m.dialog)
	}
}

func TestActivityShowsElapsedInStatusBar(t *testing.T) {
	m := newModel(t)
	m = feed(t, m, string(domain.EventRoundStarted), domain.RoundStartedPayload{Round: 1})
	m.activityAt = time.Now().Add(-65 * time.Second)

	bar := stripANSI(m.renderStatusBar(140, false))
	if !strings.Contains(bar, "等待模型响应") {
		t.Fatalf("状态栏应显示当前动作: %q", bar)
	}
	if !strings.Contains(bar, "1m05s") {
		t.Fatalf("状态栏应显示已耗时: %q", bar)
	}
}

func TestActivityClearedOnTerminal(t *testing.T) {
	m := newModel(t)
	m.runTaskID = "tsk_1"
	m = feed(t, m, string(domain.EventTaskStatus), domain.TaskStatusPayload{
		From: domain.TaskRunning, To: domain.TaskCompleted,
	})
	if m.activity != "" {
		t.Fatalf("任务结束应清掉当前动作，实际 %q", m.activity)
	}
	if strings.Contains(stripANSI(m.renderStatusBar(140, false)), "⏱") {
		t.Fatal("任务结束后状态栏不该再显示耗时")
	}
}

func TestCompactArgsHidesJSONPlumbing(t *testing.T) {
	cases := map[string]string{
		"read_file":   `{"path":"a/b.go"}`,
		"grep":        `{"pattern":"TODO","path":"."}`,
		"run_command": `{"argv":["go","test","./..."]}`,
		"skill":       `{"name":"grilling"}`,
	}
	wants := map[string]string{
		"read_file":   "a/b.go",
		"grep":        "TODO",
		"run_command": "go test ./...",
		"skill":       "grilling",
	}
	for name, raw := range cases {
		if got := compactArgs(name, json.RawMessage(raw)); got != wants[name] {
			t.Errorf("%s: 期望 %q，得到 %q", name, wants[name], got)
		}
	}
}

func TestActivitySurvivesNarrowStatusBar(t *testing.T) {
	m := newModel(t)
	m = feed(t, m, string(domain.EventRoundStarted), domain.RoundStartedPayload{Round: 3})
	bar := stripANSI(m.renderStatusBar(72, false))
	if !strings.Contains(bar, "等待模型响应") {
		t.Fatalf("72 列时也应保留当前动作（可丢的是任务号与轮次）: %q", bar)
	}
}
