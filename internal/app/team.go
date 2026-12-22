package app

import (
	"log/slog"
	"strings"

	"github.com/kennethfan/jiaoag/internal/prompt"
	"github.com/kennethfan/jiaoag/internal/team"
)

// loadTeam 加载团队资产目录（team.dir）。未配置返回 nil；出错时记录告警并
// 返回尽量完整的部分（坏文件被跳过）——团队资产是增强，不是运行前提。
func loadTeam(dir string, log *slog.Logger) *team.Assets {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	assets, err := team.Discover(dir)
	if err != nil {
		if log != nil {
			log.Warn("加载团队资产时出现问题，已跳过坏项", "dir", dir, "error", err)
		}
	}
	if assets == nil || assets.Empty() {
		return nil
	}
	if log != nil {
		d := assets.Digest
		if len(d) > 12 {
			d = d[:12]
		}
		log.Debug("已加载团队资产", "dir", assets.Dir, "summary", assets.Summary(), "digest", d)
	}
	return assets
}

// teamLayers 把团队提示转成提示层，来源带相对路径（team:prompts/10-style.md），
// 审计与 hash 能看出哪段来自团队目录。
func teamLayers(a *team.Assets) []prompt.Layer {
	if a == nil {
		return nil
	}
	out := make([]prompt.Layer, 0, len(a.Prompts))
	for _, p := range a.Prompts {
		out = append(out, prompt.Layer{Source: "team:" + p.Path, Text: p.Text})
	}
	return out
}

// teamMemory 返回团队记忆正文（没有则为空）。
func teamMemory(a *team.Assets) string {
	if a == nil {
		return ""
	}
	return a.Memory
}

// appendTeamSkillDirs 把团队技能目录接在机器级目录之后（项目级目录由调用方
// 再用 joinProjectSkillDirs 接在后面，构成 机器 < 团队 < 项目 的优先级）。
func appendTeamSkillDirs(base []string, a *team.Assets) []string {
	if a == nil || len(a.SkillDirs) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(a.SkillDirs))
	out = append(out, base...)
	out = append(out, a.SkillDirs...)
	return out
}
