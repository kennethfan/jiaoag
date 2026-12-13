package tui

import (
	"fmt"

	"github.com/kennethfan/jiaoag/internal/protocol"
)

// 花费折算。
//
// 价格来自 provider 配置（美元 / 百万 token），token 数来自 task.status 的
// 累计值。两者相乘就是可解释的估算：不比供应商账单精确（缓存命中、阶梯价、
// 折扣都不在内），但足够判断「这一趟贵不贵」。
func usageCost(promptTokens, completionTokens int, p protocol.ProviderPrice) float64 {
	return (float64(promptTokens)*p.InputPerMTok + float64(completionTokens)*p.OutputPerMTok) / 1e6
}

// priceFor 找当前供应商的单价：会话指定过的优先，否则用默认供应商。
// 找不到返回 false——界面据此显示「未配置」，而不是假装免费。
func (m *Model) priceFor(provider string) (protocol.ProviderPrice, bool) {
	if m.sideInfo == nil || len(m.sideInfo.Providers) == 0 {
		return protocol.ProviderPrice{}, false
	}
	want := provider
	if want == "" {
		want = m.sideInfo.DefaultProvider
	}
	for _, p := range m.sideInfo.Providers {
		if p.Name == want {
			return p, true
		}
	}
	// 会话没写供应商、配置里也只有一个带价的供应商：那就是它。
	if want == "" && len(m.sideInfo.Providers) == 1 {
		return m.sideInfo.Providers[0], true
	}
	return protocol.ProviderPrice{}, false
}

// addTaskCost 在任务终态把这一趟的用量折成花费累加。
func (m *Model) addTaskCost(promptTokens, completionTokens int) {
	if promptTokens+completionTokens == 0 {
		return
	}
	p, ok := m.priceFor(m.sessionProvider)
	if !ok {
		return
	}
	m.costUSD += usageCost(promptTokens, completionTokens, p)
	m.costKnown = true
}

// formatUSD 按量级选精度：一次问几句是 $0.0008，跑一天是 $3.42。
// 固定两位小数会把小额显示成 $0.00，看起来像没记。
func formatUSD(v float64) string {
	switch {
	case v == 0:
		return "$0.00"
	case v < 0.01:
		return fmt.Sprintf("$%.4f", v)
	case v < 1:
		return fmt.Sprintf("$%.3f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}

// modelUsage 是单个模型在本会话里的累计用量。
type modelUsage struct {
	tasks  int
	prompt int
	output int
}

// addTaskUsage 在任务终态累计用量。它和 addTaskCost 分开：没有配价时
// 也要能看用量，价格只是可选的第二层。
func (m *Model) addTaskUsage(model string, promptTokens, completionTokens int) {
	if promptTokens+completionTokens == 0 {
		return
	}
	if model == "" {
		model = m.sessionModel
	}
	if model == "" {
		model = "(未知模型)"
	}
	m.usageTasks++
	m.usagePrompt += promptTokens
	m.usageOutput += completionTokens
	if m.usageByModel == nil {
		m.usageByModel = make(map[string]*modelUsage)
	}
	u := m.usageByModel[model]
	if u == nil {
		u = &modelUsage{}
		m.usageByModel[model] = u
	}
	u.tasks++
	u.prompt += promptTokens
	u.output += completionTokens
}
