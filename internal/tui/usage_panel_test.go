package tui

import (
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/protocol"
)

// usageModel 造一个配好单价、已有上下文的模型。
func usageModel(t *testing.T) *Model {
	t.Helper()
	m := newModel(t)
	m.width, m.height = 120, 30
	m.sessionProvider, m.sessionModel = "agnes", "agnes-3.0-flash"
	m.sideInfo = &protocol.RuntimeInfoPayload{
		DefaultProvider: "agnes",
		Providers: []protocol.ProviderPrice{
			{Name: "agnes", InputPerMTok: 0.5, OutputPerMTok: 1.5},
		},
	}
	m.turnModel = "agnes-3.0-flash"
	m.contextTokens, m.contextBudget = 5200, 32000
	return m
}

func TestUsageCommandOpensPanel(t *testing.T) {
	m := usageModel(t)
	typeText(t, m, "/usage")
	if _, cmd := m.handleKey(keyMsg("enter")); cmd != nil {
		t.Fatal("本地面板不该发请求")
	}
	if !m.usagePanel {
		t.Fatal("/usage 应打开面板")
	}
}

func TestUsagePanelShowsEmptyStateBeforeTasks(t *testing.T) {
	m := usageModel(t)
	view := stripANSI(m.renderUsagePanel())
	if !strings.Contains(view, "还没有完成的任务") {
		t.Fatalf("空态提示缺失：\n%s", view)
	}
}

func TestUsagePanelAggregatesTasksAndModels(t *testing.T) {
	m := usageModel(t)
	m.addTaskUsage("agnes-3.0-flash", 9000, 300)
	m.addTaskUsage("agnes-3.0-flash", 1000, 100)
	m.addTaskUsage("deepseek-v4", 2000, 50)
	m.addTaskCost(12000, 450)

	view := stripANSI(m.renderUsagePanel())
	for _, want := range []string{
		"用量", "3 个", "12.0k tok", "花费", "按模型",
		"agnes-3.0-flash", "2 任务", "deepseek-v4", "1 任务", "上下文",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("面板缺少 %q：\n%s", want, view)
		}
	}
}

func TestUsagePanelWithoutPricingSaysSo(t *testing.T) {
	m := usageModel(t)
	m.sideInfo = nil
	m.addTaskUsage("m", 100, 10)
	view := stripANSI(m.renderUsagePanel())
	if !strings.Contains(view, "未配置单价") {
		t.Fatalf("没配价时应说明：\n%s", view)
	}
}

func TestUsagePanelClosesOnEsc(t *testing.T) {
	m := usageModel(t)
	m.usagePanel = true
	m.handleUsageKey("esc")
	if m.usagePanel {
		t.Fatal("esc 应关闭面板")
	}
}
