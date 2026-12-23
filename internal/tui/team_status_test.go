package tui

import (
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/protocol"
)

func statusValue(rows [][2]string, label string) string {
	for _, r := range rows {
		if r[0] == label {
			return r[1]
		}
	}
	return ""
}

func TestStatusPanelShowsTeamAssets(t *testing.T) {
	rows := statusRows(protocol.RuntimeInfoPayload{
		TeamDir: "/home/me/team-config", TeamPrompts: 2, TeamSkills: 1, TeamMemory: true,
		TeamDigest: "abcdef0123456789",
	})
	got := statusValue(rows, "团队资产")
	for _, want := range []string{"team-config", "提示 2 个", "技能 1 个", "记忆 1 份", "abcdef012345"} {
		if !strings.Contains(got, want) {
			t.Fatalf("团队资产行缺少 %q：%q", want, got)
		}
	}

	empty := statusRows(protocol.RuntimeInfoPayload{})
	if got := statusValue(empty, "团队资产"); got != "未配置" {
		t.Fatalf("未配置团队目录时应显示「未配置」，实际 %q", got)
	}

	fallback := statusRows(protocol.RuntimeInfoPayload{TeamMemory: true})
	if got := statusValue(fallback, "团队资产"); got != ".jiaoag/memory/team.md · 记忆 1 份" {
		t.Fatalf("项目内兜底团队记忆显示 = %q", got)
	}
}
