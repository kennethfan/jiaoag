package tui

import (
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/protocol"
)

func TestModeCommandSendsFrame(t *testing.T) {
	m := newModel(t)
	m.openTab("ses_1", "会话", "", "")
	typeText(t, m, "/mode plan")
	_, cmd := m.Update(keyMsg("enter"))
	if cmd == nil {
		t.Fatal("/mode plan 应发送 session.mode")
	}
	if m.input != "" {
		t.Fatalf("命令提交后输入行应清空，实际 %q", m.input)
	}
	// 立即反映到本地：模式决定工具集，按下去之后界面不该还显示旧档位。
	if m.sessionMode != string(domain.ModePlan) {
		t.Fatalf("本地模式 = %q，应为 plan", m.sessionMode)
	}
	if m.currentTab() == nil || m.currentTab().Mode != string(domain.ModePlan) {
		t.Fatal("标签上的模式应同步")
	}
}

func TestShiftTabCyclesModes(t *testing.T) {
	m := newModel(t)
	want := []string{string(domain.ModeCode), string(domain.ModePlan), string(domain.ModeWork)}
	for i, expected := range want {
		if _, cmd := m.Update(keyMsg("shift+tab")); cmd == nil {
			t.Fatalf("第 %d 次 shift+tab 应发送请求", i+1)
		}
		if m.sessionMode != expected {
			t.Fatalf("第 %d 次 shift+tab 后 = %q，应为 %q", i+1, m.sessionMode, expected)
		}
	}
}

func TestModeSetFrameConfirmsAndPrints(t *testing.T) {
	m := newModel(t)
	env, err := protocol.New(protocol.TypeSessionModeSet, protocol.SessionPayload{ID: "ses_1", Mode: string(domain.ModeCode)})
	if err != nil {
		t.Fatal(err)
	}
	m.handleEnvelope(env)
	if m.sessionMode != string(domain.ModeCode) {
		t.Fatalf("回包后模式 = %q，应为 code", m.sessionMode)
	}
	if !strings.Contains(strings.Join(m.dialog, "\n"), "模式已切换：代码") {
		t.Fatalf("应提示模式已切换：%v", m.dialog)
	}
}

func TestModeUpdatedEventAppliesOnReplay(t *testing.T) {
	m := newModel(t)
	m.handleEnvelope(eventFrame(t, "ses_1", string(domain.EventSessionUpdated),
		domain.SessionUpdatedPayload{Provider: "agnes", Model: "m", Mode: string(domain.ModePlan)}))
	if m.sessionMode != string(domain.ModePlan) {
		t.Fatalf("回放 session.updated 后模式 = %q，应为 plan", m.sessionMode)
	}
	// 模式事件不该被误报成「模型已切换」。
	if strings.Contains(strings.Join(m.dialog, "\n"), "模型已切换") {
		t.Fatal("模式切换不该打印模型切换")
	}
}

func TestModeChipOnlyShowsNonDefault(t *testing.T) {
	m := newModel(t)
	m.width, m.height = 120, 24
	if view := stripANSI(m.View().Content); strings.Contains(view, "[计划]") || strings.Contains(view, "[代码]") {
		t.Fatal("默认 work 不该显示档位标记")
	}
	m.sessionMode = string(domain.ModePlan)
	if view := stripANSI(m.View().Content); !strings.Contains(view, "[计划]") {
		t.Fatal("计划模式应在 composer 底行显示标记")
	}
	m.sessionMode = string(domain.ModeCode)
	if view := stripANSI(m.View().Content); !strings.Contains(view, "[代码]") {
		t.Fatal("代码模式应在 composer 底行显示标记")
	}
}

func TestModeCommandPrintsUsageWithoutArgument(t *testing.T) {
	m := newModel(t)
	typeText(t, m, "/mode")
	if _, cmd := m.Update(keyMsg("enter")); cmd != nil {
		t.Fatal("不带参数的 /mode 只应打印用法，不发请求")
	}
	if !strings.Contains(strings.Join(m.dialog, "\n"), "/mode plan") {
		t.Fatalf("应打印用法：%v", m.dialog)
	}
}
