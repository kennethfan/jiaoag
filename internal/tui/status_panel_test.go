package tui

import (
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/protocol"
)

func runtimeInfoFrame(t *testing.T, info protocol.RuntimeInfoPayload) protocol.Envelope {
	t.Helper()
	env, err := protocol.New(protocol.TypeRuntimeInfoResult, info)
	if err != nil {
		t.Fatalf("构造 runtime.info.result: %v", err)
	}
	return env
}

func sampleRuntimeInfo() protocol.RuntimeInfoPayload {
	return protocol.RuntimeInfoPayload{
		Kind:                "tui",
		RuntimeID:           "host:123:1",
		Workspace:           "/tmp/ws",
		ServerVersion:       "0.1.0-dev",
		PolicyVersion:       "builtin-5",
		PolicyHash:          "2f1b06c9648a7bcd",
		PolicyRules:         9,
		Backend:             "sandbox",
		WriteApproval:       "workspace",
		ProjectMode:         "ask",
		MaxRounds:           24,
		MaxConcurrentTasks:  4,
		ContextBudgetTokens: 32000,
		ApprovalTTL:         "12h",
		BuiltinTools:        14,
		MCPServers:          2,
		Skills:              65,
		ManualSkills:        15,
	}
}

func TestStatusCommandAsksRuntimeInfo(t *testing.T) {
	m := newModel(t)
	typeText(t, m, "/status")
	_, cmd := m.handleKey(keyMsg("enter"))
	if cmd == nil {
		t.Fatal("应该发出 runtime.info")
	}
	if m.statusPanel != nil {
		t.Fatal("等回包期间不该先开面板")
	}
	if !strings.Contains(strings.Join(m.dialog, "\n"), "正在获取运行时信息") {
		t.Fatalf("应有提示行：%v", m.dialog)
	}
}

func TestRuntimeInfoResultOpensPanel(t *testing.T) {
	m := newModel(t)
	m.infoAsked = true
	m.handleEnvelope(runtimeInfoFrame(t, sampleRuntimeInfo()))
	if m.statusPanel == nil {
		t.Fatal("runtime.info.result 应该打开面板")
	}
	view := stripANSI(m.renderStatusPanel())
	for _, want := range []string{
		"ⓘ 运行时", "builtin-5", "9 条规则", "2f1b06c9648a", "sandbox",
		"workspace（工作区与临时目录免审）", "24 轮", "并发 4", "32k",
		"内置 14", "MCP 2 台", "65 个（仅手动 15）", "12h",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("面板缺少 %q：\n%s", want, view)
		}
	}
}

// 没配的东西不占行：否则一半面板是「0 台」「未知」。
func TestStatusRowsSkipEmptyValues(t *testing.T) {
	joined := ""
	for _, row := range statusRows(protocol.RuntimeInfoPayload{Kind: "tui"}) {
		joined += row[0] + "\n"
	}
	for _, absent := range []string{"策略", "执行", "写入审批", "工具", "技能", "数据库"} {
		if strings.Contains(joined, absent) {
			t.Fatalf("空值不该占一行：%q 出现在 %v", absent, joined)
		}
	}
}

func TestStatusKeyClosesPanel(t *testing.T) {
	m := newModel(t)
	m.infoAsked = true
	m.handleEnvelope(runtimeInfoFrame(t, sampleRuntimeInfo()))
	m.handleStatusKey("esc")
	if m.statusPanel != nil {
		t.Fatal("esc 应该关闭面板")
	}
}
