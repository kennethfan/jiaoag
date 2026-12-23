package app

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/prompt"
	"github.com/kennethfan/jiaoag/internal/team"
	"github.com/kennethfan/jiaoag/internal/workspace"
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

// teamMemoryText 决定注入的团队记忆：配了 team.dir 时只认团队目录里的
// memory.md（不叠加项目内兜底）；未配置时退回工作区 .jiaoag/memory/team.md。
func teamMemoryText(a *team.Assets, teamDir, wsRoot string, log *slog.Logger) string {
	if strings.TrimSpace(teamDir) != "" {
		return teamMemory(a)
	}
	return loadProjectTeamMemory(wsRoot, log)
}

// loadProjectTeamMemory 在未配置 team.dir 时读取项目内兜底的团队记忆
// （.jiaoag/memory/team.md，ADR-0071）。不存在或读失败都返回空串；读失败只
// 告警，不让任务失败。
func loadProjectTeamMemory(root string, log *slog.Logger) string {
	if strings.TrimSpace(root) == "" {
		return ""
	}
	text, exists, err := team.ReadMemory(root, team.ProjectMemoryRel)
	if err != nil {
		if log != nil {
			log.Warn("读取项目团队记忆失败，已忽略", "error", err)
		}
		return ""
	}
	if !exists {
		return ""
	}
	if log != nil {
		log.Debug("已加载项目团队记忆", "path", team.ProjectMemoryRel)
	}
	return text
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

// auditTeamRemember 是 /team-remember 直接写入团队记忆的审计动作名。
const auditTeamRemember = "team.memory.remember"

// TeamRemember 由人类显式命令（TUI /team-remember）直接追加一条团队记忆。
//
// 与 remember 工具不同：人的显式输入本身就是授权，不再走任务里的 diff 审批；
// 但仍保留同一套校验（去重、单条/总量上限）、CAS（写入前重读确认没被别人
// 改过）与独立审计（记录会话、路径、条目与操作人）。落点由 MemoryLocation
// 决定：配了 team.dir 写团队目录，没配写工作区 .jiaoag/memory/team.md。
func (a *App) TeamRemember(ctx context.Context, id domain.SessionID, text, user string) (path, entry string, err error) {
	if a.closedNow() {
		return "", "", ErrAppClosed
	}
	sess, err := a.store.GetSession(ctx, id)
	if err != nil {
		return "", "", err
	}
	var teamDir string
	if deps := a.currentRuntime(); deps != nil {
		teamDir = deps.TeamDir
	}
	loc := team.MemoryLocation(teamDir, sess.Workspace)
	ws, err := workspace.New(loc.Dir)
	if err != nil {
		return "", "", fmt.Errorf("团队记忆目录不可用: %w", err)
	}
	for attempt := 0; attempt < 3; attempt++ {
		old, exists, serr := ws.Snapshot(loc.Rel)
		if serr != nil {
			return "", "", serr
		}
		entry, content, aerr := team.AppendMemory(old, exists, text, time.Now())
		if aerr != nil {
			return "", "", aerr
		}
		// 写入前再读一遍：内容变了说明有人并发写入，重读后重新生成（CAS 语义）。
		fresh, freshExists, ferr := ws.Snapshot(loc.Rel)
		if ferr != nil {
			return "", "", ferr
		}
		if freshExists != exists || !bytes.Equal(fresh, old) {
			continue
		}
		if werr := ws.Write(loc.Rel, content); werr != nil {
			return "", "", fmt.Errorf("写入团队记忆失败: %w", werr)
		}
		if aerr := a.store.AppendAudit(ctx, domain.AuditRecord{
			Actor:     "user",
			Principal: user,
			Action:    auditTeamRemember,
			Detail: team.MemoryAuditDetail{
				SessionID: string(id),
				Path:      loc.Display,
				Entry:     entry,
				User:      user,
			}.Marshal(),
		}); aerr != nil {
			return "", "", fmt.Errorf("团队记忆已写入，但审计记录失败: %w", aerr)
		}
		return loc.Display, entry, nil
	}
	return "", "", fmt.Errorf("团队记忆正被其他写入修改，请稍后重试")
}
