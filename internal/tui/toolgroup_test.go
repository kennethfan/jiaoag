package tui

import (
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
)

// toolPairs 造两条工具调用：同一轮里连续两次 read_file。
func twoToolCalls(t *testing.T, m *Model) *Model {
	t.Helper()
	m = feed(t, m, string(domain.EventAssistantMessage), domain.AssistantMessagePayload{
		Round: 1,
		ToolCalls: []domain.AssistantToolCallPayload{
			{ID: "call_a", Name: "read_file", Args: []byte(`{"path":"a.go"}`)},
			{ID: "call_b", Name: "read_file", Args: []byte(`{"path":"b.go"}`)},
		},
	})
	m = feed(t, m, string(domain.EventToolResult), domain.ToolResultPayload{
		Tool: "read_file", ToolCallID: "call_a", Status: "succeeded", DurationMS: 400,
	})
	m = feed(t, m, string(domain.EventToolResult), domain.ToolResultPayload{
		Tool: "read_file", ToolCallID: "call_b", Status: "succeeded", DurationMS: 600,
	})
	return m
}

// 连续调用折成一行汇总：成员行不再逐条占屏，但统计与耗时可见。
func TestToolCallsCollapseIntoOneSummary(t *testing.T) {
	m := newModel(t)
	m.width, m.height = 100, 30
	m = twoToolCalls(t, m)

	view := stripANSI(m.View().Content)
	if !strings.Contains(view, "⚙ 2 次调用") {
		t.Fatalf("缺少汇总行：\n%s", view)
	}
	if !strings.Contains(view, "read_file×2") {
		t.Fatalf("汇总行没有计数：\n%s", view)
	}
	if !strings.Contains(view, "1.0s") {
		t.Fatalf("汇总行没有累计耗时：\n%s", view)
	}
	if strings.Contains(view, "a.go") || strings.Contains(view, "b.go") {
		t.Fatalf("收起时成员行不该出现：\n%s", view)
	}
	if !strings.Contains(view, "点击展开") {
		t.Fatalf("收起状态应提示可展开：\n%s", view)
	}
}

// 只有一次调用时不折叠：那时汇总行反而不如调用行具体。
func TestSingleToolCallStaysVisible(t *testing.T) {
	m := newModel(t)
	m.width, m.height = 100, 30
	m = feed(t, m, string(domain.EventAssistantMessage), toolCallPayload("call_one", "read_file", "a.go"))

	view := stripANSI(m.View().Content)
	if strings.Contains(view, "1 次调用") {
		t.Fatalf("单次调用不该出汇总行：\n%s", view)
	}
	if !strings.Contains(view, "⚙ read_file a.go") {
		t.Fatalf("调用行应当可见：\n%s", view)
	}
}

// 展开后成员行按原样回到界面，再收起又消失。
func TestToolGroupExpandsAndCollapses(t *testing.T) {
	m := newModel(t)
	m.width, m.height = 100, 30
	m = twoToolCalls(t, m)

	if len(m.toolGroupList) != 1 {
		t.Fatalf("应只有一个分组，实际 %d", len(m.toolGroupList))
	}
	g := m.toolGroupList[0]
	if !m.toggleToolGroupAt(m.summaryIndex(g.id)) {
		t.Fatal("点汇总行应能展开")
	}
	view := stripANSI(m.View().Content)
	if !strings.Contains(view, "a.go") || !strings.Contains(view, "b.go") {
		t.Fatalf("展开后应看到成员行：\n%s", view)
	}
	if !strings.Contains(view, "点击收起") {
		t.Fatalf("展开状态应提示可收起：\n%s", view)
	}

	m.toggleToolGroupAt(m.summaryIndex(g.id))
	if strings.Contains(stripANSI(m.View().Content), "a.go") {
		t.Fatal("收起后成员行应再次隐藏")
	}
}

// 模型插话是断点：之后的调用另起一组，不能把两段工作算成一批。
func TestNonToolLineBreaksGroup(t *testing.T) {
	m := newModel(t)
	m = feed(t, m, string(domain.EventAssistantMessage), toolCallPayload("call_1", "read_file", "a.go"))
	m = feed(t, m, string(domain.EventAssistantMessage), domain.AssistantMessagePayload{
		Round: 1, Text: "先看一眼 a.go，再改 b.go",
	})
	m = feed(t, m, string(domain.EventAssistantMessage), toolCallPayload("call_2", "edit_file", "b.go"))

	if len(m.toolGroupList) != 2 {
		t.Fatalf("插话之后应另起一组，实际 %d 组", len(m.toolGroupList))
	}
	if got := m.toolGroupList[1].names["edit_file"]; got != 1 {
		t.Fatalf("第二组应只含 edit_file，实际 %v", m.toolGroupList[1].names)
	}
}

// 失败与拒绝分别计数：它们是不同的结局，界面上也不该混成「都出错了」。
func TestToolGroupCountsFailuresAndDenials(t *testing.T) {
	m := newModel(t)
	m = feed(t, m, string(domain.EventAssistantMessage), domain.AssistantMessagePayload{
		Round: 1,
		ToolCalls: []domain.AssistantToolCallPayload{
			{ID: "call_x", Name: "run_command", Args: []byte(`{"argv":["false"]}`)},
			{ID: "call_y", Name: "write_file", Args: []byte(`{"path":"a.go","content":"x"}`)},
		},
	})
	m = feed(t, m, string(domain.EventToolResult), domain.ToolResultPayload{
		Tool: "run_command", ToolCallID: "call_x", Status: "failed", IsError: true, DurationMS: 20,
	})
	m = feed(t, m, string(domain.EventToolResult), domain.ToolResultPayload{
		Tool: "write_file", ToolCallID: "call_y", Status: string(domain.ToolDenied), DurationMS: 1,
	})

	g := m.toolGroupList[0]
	if g.failed != 1 || g.denied != 1 {
		t.Fatalf("统计不对：failed=%d denied=%d", g.failed, g.denied)
	}
	summary := g.summary()
	if !strings.Contains(summary, "1 出错") || !strings.Contains(summary, "1 拒绝") {
		t.Fatalf("汇总行应分别报出错与拒绝：%s", summary)
	}
}

// summaryIndex 找到某分组的汇总行下标，供测试点它。
func (m *Model) summaryIndex(gid string) int {
	prefix := toolGroupSumMark + gid + toolGroupSumMark
	for i, line := range m.dialog {
		if strings.HasPrefix(line, prefix) {
			return i
		}
	}
	return -1
}
