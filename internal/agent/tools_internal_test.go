package agent

import (
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/tools"
)

// 系统提示里的工具清单只放名字：描述与 schema 已经随请求体的 tools 字段
// 发过一次，再在提示里重复一遍等于每轮多付几 KB。
func TestToolsSectionListsNamesOnly(t *testing.T) {
	specs := []tools.Spec{
		{Name: "read_file", Description: "读取工作区文件，支持 offset 与 limit"},
		{Name: "run_command", Description: "执行白名单内的命令，返回合并后的输出"},
	}
	got := toolsSection(specs)

	for _, name := range []string{"read_file", "run_command"} {
		if !strings.Contains(got, name) {
			t.Errorf("工具清单应包含 %q：%q", name, got)
		}
	}
	for _, desc := range []string{"支持 offset", "白名单内的命令"} {
		if strings.Contains(got, desc) {
			t.Errorf("工具清单不该重复描述（%q）：%q", desc, got)
		}
	}
	if strings.Contains(got, "\n") {
		t.Errorf("工具清单应是单行：%q", got)
	}
}

func TestToolsSectionEmpty(t *testing.T) {
	if got := toolsSection(nil); got != "（当前没有可用工具）" {
		t.Fatalf("没有工具时的占位文案变了：%q", got)
	}
}
