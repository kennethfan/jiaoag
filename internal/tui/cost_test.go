package tui

import (
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/protocol"
)

func pricedModel(t *testing.T) *Model {
	t.Helper()
	m := newModel(t)
	m.fullscreen = true
	m.width, m.height = 130, 30
	m.sessionID = "ses_1"
	m.sessionProvider = "agnes"
	m.sideInfo = &protocol.RuntimeInfoPayload{
		DefaultProvider: "agnes",
		Providers: []protocol.ProviderPrice{
			{Name: "agnes", InputPerMTok: 0.5, OutputPerMTok: 1.5},
		},
	}
	return m
}

// 一次任务的花费 = 输入 × 输入单价 + 输出 × 输出单价，单位是百万 token。
func TestUsageCostMath(t *testing.T) {
	p := protocol.ProviderPrice{InputPerMTok: 0.5, OutputPerMTok: 1.5}
	// 1M 输入 + 1M 输出 = 0.5 + 1.5 = 2 美元。
	if got := usageCost(1_000_000, 1_000_000, p); got != 2.0 {
		t.Fatalf("1M/1M 应为 $2.00，实际 %v", got)
	}
	// 一次小请求：3300 输入 + 400 输出 = 0.00165 + 0.0006。
	got := usageCost(3300, 400, p)
	want := 3300*0.5/1e6 + 400*1.5/1e6
	if diff := got - want; diff > 1e-12 || diff < -1e-12 {
		t.Fatalf("小额折算不对：%v != %v", got, want)
	}
}

func TestFormatUSDUsesMagnitude(t *testing.T) {
	cases := map[float64]string{
		0:      "$0.00",
		0.0008: "$0.0008",
		0.0123: "$0.012",
		3.4240: "$3.42",
	}
	for in, want := range cases {
		if got := formatUSD(in); got != want {
			t.Fatalf("formatUSD(%v) = %q，期望 %q", in, got, want)
		}
	}
}

// 任务终态才折价：中途状态带的是同一个累计值，重复加会翻倍。
func TestTaskCostAccumulatesOnlyAtTerminal(t *testing.T) {
	m := pricedModel(t)
	payload := domainTaskStatus(t, "running", 1000, 200)
	m.handleEvent(payload)
	if m.costKnown || m.costUSD != 0 {
		t.Fatalf("运行中不该计费：%v", m.costUSD)
	}
	m.handleEvent(domainTaskStatus(t, "completed", 3300, 400))
	want := 3300*0.5/1e6 + 400*1.5/1e6
	if diff := m.costUSD - want; diff > 1e-12 || diff < -1e-12 {
		t.Fatalf("终态花费 %v，期望 %v", m.costUSD, want)
	}
	if !m.costKnown {
		t.Fatal("有价格时应标记 costKnown")
	}
}

// 没配价格的供应商不显示花费：猜一个数字比不显示更糟。
func TestCostHiddenWithoutPricing(t *testing.T) {
	m := newModel(t)
	m.sessionProvider = "agnes"
	m.handleEvent(domainTaskStatus(t, "completed", 1000, 100))
	if m.costKnown {
		t.Fatal("没配价不该显示花费")
	}
	if view := stripANSI(m.View().Content); strings.Contains(view, "花费") {
		t.Fatalf("界面不该出现花费：\n%s", view)
	}
}

// 侧栏要能看见花费与单价，两者配套才有解释力。
func TestSidebarShowsCostAndRate(t *testing.T) {
	m := pricedModel(t)
	m.handleEvent(domainTaskStatus(t, "completed", 1_000_000, 1_000_000))
	view := stripANSI(m.View().Content)
	for _, want := range []string{"花费", "$2.00", "计价", "0.50 / 1.50 每 M"} {
		if !strings.Contains(view, want) {
			t.Fatalf("右栏缺少 %q：\n%s", want, view)
		}
	}
}

func domainTaskStatus(t *testing.T, to string, prompt, output int) protocol.Envelope {
	t.Helper()
	return eventFrame(t, "ses_1", "task.status", map[string]any{
		"from":              "running",
		"to":                to,
		"prompt_tokens":     prompt,
		"completion_tokens": output,
	})
}
