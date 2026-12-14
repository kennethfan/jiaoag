package agent

import (
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/prompt"
	"github.com/kennethfan/jiaoag/internal/tools"
	"github.com/kennethfan/jiaoag/internal/workspace"
)

func modeAgent(t *testing.T, mode string) *Agent {
	t.Helper()
	ws, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	registry, err := tools.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	return &Agent{opts: Options{
		Workspace:    ws,
		Tools:        registry,
		Model:        "test-model",
		SystemLayers: []prompt.Layer{prompt.Builtin()},
		Mode:         mode,
	}}
}

func TestSystemAddsModeLayer(t *testing.T) {
	plan, err := modeAgent(t, string(domain.ModePlan)).system()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.Text, "当前模式：计划") {
		t.Fatal("计划模式的提示层缺失")
	}
	// 模式层紧贴内置核心之后：它约束这一轮怎么工作，但不覆盖安全边界。
	if strings.Index(plan.Text, "当前模式：计划") < strings.Index(plan.Text, "工作方式") {
		t.Fatal("模式层应追加在内置核心之后")
	}

	code, err := modeAgent(t, string(domain.ModeCode)).system()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(code.Text, "当前模式：代码") {
		t.Fatal("代码模式的提示层缺失")
	}
	if plan.Hash == code.Hash {
		t.Fatal("不同模式的系统提示 hash 必须不同：任务靠它冻结当时的环境")
	}

	work, err := modeAgent(t, string(domain.ModeWork)).system()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(work.Text, "当前模式") {
		t.Fatal("工作模式是默认档，不该多付一层 token")
	}
}
