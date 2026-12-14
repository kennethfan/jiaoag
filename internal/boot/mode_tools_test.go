package boot

import (
	"testing"

	"github.com/kennethfan/jiaoag/internal/config"
	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/tools"
	"github.com/kennethfan/jiaoag/internal/workspace"
)

// toolNames 收集内置工具的名单，便于断言「计划模式摘掉了哪些」。
func toolNames(ts []tools.Tool) map[string]bool {
	out := make(map[string]bool, len(ts))
	for _, t := range ts {
		out[t.Spec().Name] = true
	}
	return out
}

func TestBuiltinToolsTrimForPlanMode(t *testing.T) {
	ws, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}

	readOnly := []string{"read_file", "grep", "glob", "git_status", "git_diff", "git_log"}
	writeTools := []string{"write_file", "edit_file", "run_command", "check_command",
		"read_output", "stop_command", "remember"}

	plan := toolNames(builtinTools(ws, tools.RuntimeEnv{Mode: string(domain.ModePlan)}, cfg))
	for _, name := range readOnly {
		if !plan[name] {
			t.Fatalf("计划模式应保留只读工具 %s，实际 %v", name, plan)
		}
	}
	for _, name := range writeTools {
		if plan[name] {
			t.Fatalf("计划模式不该出现 %s：写入与执行类工具必须摘掉，实际 %v", name, plan)
		}
	}

	full := toolNames(builtinTools(ws, tools.RuntimeEnv{Mode: string(domain.ModeCode)}, cfg))
	for _, name := range append(readOnly, writeTools...) {
		if !full[name] {
			t.Fatalf("代码模式应有全部内置工具，缺 %s，实际 %v", name, full)
		}
	}
}
