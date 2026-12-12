package agent

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/patch"
	"github.com/kennethfan/jiaoag/internal/tools"
	"github.com/kennethfan/jiaoag/internal/workspace"
)

// waitingApprovalEvent 产生「任务开始等待审批」的状态事件。
//
// 阻塞在审批上的任务必须显式投影成 waiting_approval：只记工具调用会让界面
// 与事后排查始终看到 running，「等你批准」和「正在执行」分不开（v1 的任务
// 生命周期是 running ⇄ waiting_approval）。
func waitingApprovalEvent(task domain.Task) (domain.Event, error) {
	return domain.NewEvent(domain.EventTaskStatus, task.SessionID, task.ID, domain.TaskStatusPayload{
		From:   domain.TaskRunning,
		To:     domain.TaskWaitingApproval,
		Reason: "approval",
	})
}

// resumeRunningEvent 产生「裁决已落定，任务回到运行」的状态事件。
func resumeRunningEvent(task domain.Task) (domain.Event, error) {
	return domain.NewEvent(domain.EventTaskStatus, task.SessionID, task.ID, domain.TaskStatusPayload{
		From: domain.TaskWaitingApproval,
		To:   domain.TaskRunning,
	})
}

// proposeChange 走完一次写入审批：提案落库 → 等裁决 → 拒绝/过期/落盘。
//
// 每个分支只写一次原子迁移（投影 + 事件同事务）。落盘本身不产生事件，
// 真正的写入结果是随后的 proposal.applied 或 proposal.stale。
func (a *Agent) proposeChange(ctx context.Context, task domain.Task, toolCall *domain.ToolCall, prepared tools.Prepared) (tools.Result, error) {
	change := prepared.Change
	approvalID, err := domain.NewID("apr")
	if err != nil {
		return tools.Result{}, err
	}
	proposalID, err := domain.NewID("prp")
	if err != nil {
		return tools.Result{}, err
	}

	approval := &domain.Approval{
		ID:          domain.ApprovalID(approvalID),
		TaskID:      task.ID,
		ToolCallID:  toolCall.ID,
		Kind:        domain.ApprovalDiff,
		Risk:        domain.RiskMedium,
		RequestedAt: domain.Now(),
	}
	proposal := &domain.Proposal{
		ID:         domain.ProposalID(proposalID),
		TaskID:     task.ID,
		ToolCallID: toolCall.ID,
		Path:       change.Path,
		Diff:       change.Diff,
		BaseHash:   change.BaseHash,
		NewHash:    change.NewHash,
		Status:     domain.ProposalPending,
	}
	toolCall.ApprovalID = approval.ID

	created, err := domain.NewEvent(domain.EventProposalCreated, task.SessionID, task.ID,
		domain.ProposalCreatedPayload{
			ProposalID: proposal.ID,
			Path:       change.Path,
			BaseHash:   change.BaseHash,
		})
	if err != nil {
		return tools.Result{}, err
	}
	// diff 只挂在 approval.requested 上：两条事件都带一份完整 diff 会让
	// 事件日志凭空翻倍。
	requested, err := domain.NewEvent(domain.EventApprovalRequested, task.SessionID, task.ID,
		domain.ApprovalRequestedPayload{
			ApprovalID: approval.ID,
			Kind:       domain.ApprovalDiff,
			Risk:       domain.RiskMedium,
			Path:       change.Path,
			Diff:       change.Diff,
			Truncated:  change.Truncated,
			Scope:      scopeLabel(toolCall.Name, toolCall.Args),
		})
	if err != nil {
		return tools.Result{}, err
	}
	// 进入审批与任务状态同事务：审批行已落库却还显示 running，回放时
	// 就分不清「真的在执行」和「其实在等你点批准」。
	waiting, err := waitingApprovalEvent(task)
	if err != nil {
		return tools.Result{}, err
	}
	if err := a.record(ctx, task, domain.Transition{
		To:       domain.TaskWaitingApproval,
		ToolCall: toolCall,
		Approval: approval,
		Proposal: proposal,
		Events:   []domain.Event{created, requested, waiting},
	}); err != nil {
		return tools.Result{}, err
	}

	decision, err := a.opts.Recorder.AwaitApproval(ctx, ApprovalRequest{
		SessionID:  task.SessionID,
		ApprovalID: approval.ID,
		Tool:       toolCall.Name,
		Args:       toolCall.Args,
	})
	if err != nil {
		// 任务被取消：审批不能留成「永远等不到裁决」的 pending。
		// ctx 已经废了，收尾写入必须换一个不随它取消的 context。
		_ = a.expireApproval(task, toolCall, approval, proposal)
		return tools.Result{}, err
	}

	approval.Decision = decision.Decision
	approval.Source = decision.Source
	approval.ResolvedAt = domain.Now()
	approval.Note = decision.Note

	switch decision.Decision {
	case domain.DecisionAllowOnce, domain.DecisionAllowSession:
		return a.applyChange(ctx, task, toolCall, approval, proposal, change, decision.Hunks)
	default:
		// 未知裁决按拒绝处理：默认拒绝比默认放行安全。
		return a.rejectChange(ctx, task, toolCall, approval, proposal, decision, change)
	}
}

// rejectChange 处理拒绝：磁盘一个字节都不动。
func (a *Agent) rejectChange(ctx context.Context, task domain.Task, toolCall *domain.ToolCall,
	approval *domain.Approval, proposal *domain.Proposal, decision ApprovalResult, change *tools.Change) (tools.Result, error) {

	proposal.Status = domain.ProposalRejected
	toolCall.Status = domain.ToolDenied

	note := decision.Note
	if note == "" {
		note = "用户拒绝了这次写入"
	}
	resolved, err := domain.NewEvent(domain.EventApprovalResolved, task.SessionID, task.ID,
		domain.ApprovalResolvedPayload{
			ApprovalID: approval.ID,
			Decision:   approval.Decision,
			Source:     approval.Source,
			Note:       approval.Note,
		})
	if err != nil {
		return tools.Result{}, err
	}
	// 用户写的理由要原样进事件与审计：这两处是事后还原「为什么没写」的唯一
	// 依据，不能用一句固定的「用户拒绝」把它盖掉。
	rejected, err := rejectedEvent(task, proposal, note)
	if err != nil {
		return tools.Result{}, err
	}
	// 用户可能按下回车的同时取消任务：拒绝是既成事实，不能因为 ctx 一起
	// 失效就退回 pending。裁决落定就把任务转回 running，让后续轮次继续推进。
	resumed, err := resumeRunningEvent(task)
	if err != nil {
		return tools.Result{}, err
	}
	if err := a.record(context.WithoutCancel(ctx), task, domain.Transition{
		To:       domain.TaskRunning,
		ToolCall: toolCall,
		Approval: approval,
		Proposal: proposal,
		Audit: []domain.AuditRecord{{
			Actor:      auditActor(approval.Source),
			Action:     auditToolDenied,
			ToolCallID: toolCall.ID,
			Detail:     rejectedDetail(change.Path, note),
		}},
		Events: []domain.Event{resolved, rejected, resumed},
	}); err != nil {
		return tools.Result{}, err
	}
	return tools.Result{
		Content: fmt.Sprintf("%s（%s 未被修改）", note, change.Path),
		IsError: true,
	}, nil
}

// changeTarget 把提案里的展示路径还原成「哪个工作区 + 根内相对路径」。
//
// 附加根的写提案带 Root 别名；没有别名或别名已卸载时退回主根。别名在提交
// 任务时冻结在会话里，任务执行期间不会被改掉，所以这里不需要额外校验。
func (a *Agent) changeTarget(change *tools.Change) (*workspace.Workspace, string) {
	rel := change.Rel
	if rel == "" {
		rel = change.Path
	}
	if change.Root != "" && a.opts.Roots != nil {
		if ws, ok := a.opts.Roots.Get(change.Root); ok {
			return ws, rel
		}
	}
	// 临时目录不属于会话根：没有别名可查，只能按工具给出的绝对根定位。
	if change.Base != "" {
		if ws, err := workspace.New(change.Base); err == nil {
			return ws, rel
		}
	}
	return a.opts.Workspace, rel
}

// applyChange 处理批准：先做 CAS 检查，再原子落盘。
func (a *Agent) applyChange(ctx context.Context, task domain.Task, toolCall *domain.ToolCall,
	approval *domain.Approval, proposal *domain.Proposal, change *tools.Change,
	hunks []int) (tools.Result, error) {

	resolved, err := domain.NewEvent(domain.EventApprovalResolved, task.SessionID, task.ID,
		domain.ApprovalResolvedPayload{
			ApprovalID: approval.ID,
			Decision:   approval.Decision,
			Source:     approval.Source,
			Note:       approval.Note,
		})
	if err != nil {
		return tools.Result{}, err
	}

	// 裁决落定与取消撞在一起：批准是既成事实，必须落成 allow 而不是 expired；
	// 但任务已经取消，不能再动磁盘。此时把提案标 stale、调用标 canceled，
	// 并补一条 tool.result——否则审批永远 pending，历史里也少一条 tool_result。
	if cerr := ctx.Err(); cerr != nil {
		note := "任务已取消，写入未发生"
		proposal.Status = domain.ProposalStale
		toolCall.Status = domain.ToolCanceled
		toolCall.EndedAt = domain.Now()
		toolCall.Error = note
		rejected, rerr := rejectedEvent(task, proposal, note)
		if rerr != nil {
			return tools.Result{}, rerr
		}
		result, rerr := toolResultEvent(task, toolCall, domain.ToolCanceled, note)
		if rerr != nil {
			return tools.Result{}, rerr
		}
		resumed, rerr := resumeRunningEvent(task)
		if rerr != nil {
			return tools.Result{}, rerr
		}
		if rerr := a.record(context.WithoutCancel(ctx), task, domain.Transition{
			To:       domain.TaskRunning,
			ToolCall: toolCall,
			Approval: approval,
			Proposal: proposal,
			Events:   []domain.Event{resolved, rejected, result, resumed},
		}); rerr != nil {
			return tools.Result{}, rerr
		}
		return tools.Result{}, cerr
	}

	// CAS：用户审阅期间文件可能被别的进程改过。此时覆盖会静默丢掉别人的
	// 改动，所以拒绝并要求模型重新读、重新出 diff。
	target, rel := a.changeTarget(change)
	hash, exists, err := target.Hash(rel)
	if err != nil {
		return a.failChange(ctx, task, toolCall, approval, proposal, resolved, change,
			fmt.Sprintf("检查 %s 的当前内容失败：%v", change.Path, err))
	}
	if exists != change.Exists || hash != change.BaseHash {
		proposal.Status = domain.ProposalStale
		toolCall.Status = domain.ToolFailed
		rejected, err := rejectedEvent(task, proposal, "base_hash 不匹配")
		if err != nil {
			return tools.Result{}, err
		}
		resumed, err := resumeRunningEvent(task)
		if err != nil {
			return tools.Result{}, err
		}
		if rerr := a.record(context.WithoutCancel(ctx), task, domain.Transition{
			To:       domain.TaskRunning,
			ToolCall: toolCall,
			Approval: approval,
			Proposal: proposal,
			Events:   []domain.Event{resolved, rejected, resumed},
		}); rerr != nil {
			return tools.Result{}, rerr
		}
		return tools.Result{
			Content: fmt.Sprintf("stale_proposal：%s 在审批期间被修改过（期望 %s，实际 %s）。"+
				"请重新 read_file 后再提出改动", change.Path, patch.ShortHash(change.BaseHash),
				patch.ShortHash(hash)),
			IsError: true,
		}, nil
	}

	// 部分应用：只把选中的块拼回文件。旧内容从磁盘重新读一次，按块重放时
	// 逐行校对上下文，顺带确认 diff 与 CAS 看到的是同一份文件。
	var applied []int
	total := 0
	if len(hunks) > 0 {
		old, _, err := target.Snapshot(rel)
		if err != nil {
			return a.failChange(ctx, task, toolCall, approval, proposal, resolved, change,
				fmt.Sprintf("读取 %s 的当前内容失败：%v", change.Path, err))
		}
		parsed, err := patch.ParseHunks(change.Diff)
		if err != nil {
			return a.failChange(ctx, task, toolCall, approval, proposal, resolved, change,
				fmt.Sprintf("解析 %s 的 diff 失败：%v", change.Path, err))
		}
		total = len(parsed)
		selected, err := patch.Selection(total, hunks)
		if err != nil {
			return a.failChange(ctx, task, toolCall, approval, proposal, resolved, change,
				fmt.Sprintf("选择 %s 的 diff 块失败：%v", change.Path, err))
		}
		if selected != nil {
			merged, err := patch.ApplyHunks(patch.ToLF(old), change.Diff, selected)
			if err != nil {
				return a.failChange(ctx, task, toolCall, approval, proposal, resolved, change,
					fmt.Sprintf("按块应用 %s 失败：%v", change.Path, err))
			}
			content := patch.Normalize(merged, patch.LineEndings(old))
			change.NewContent = content
			change.NewHash = patch.Hash(content)
			applied = selected
		}
	}

	if err := target.Write(rel, change.NewContent); err != nil {
		return a.failChange(ctx, task, toolCall, approval, proposal, resolved, change,
			fmt.Sprintf("写入 %s 失败：%v", change.Path, err))
	}

	proposal.Status = domain.ProposalApplied
	proposal.AppliedAt = domain.Now()
	proposal.NewHash = change.NewHash
	toolCall.Status = domain.ToolSucceeded

	appliedEvent, err := domain.NewEvent(domain.EventProposalApplied, task.SessionID, task.ID,
		domain.ProposalAppliedPayload{
			ProposalID: proposal.ID,
			Path:       change.Path,
			NewHash:    change.NewHash,
			Hunks:      applied,
			TotalHunks: total,
		})
	if err != nil {
		return tools.Result{}, err
	}
	// 磁盘已经变了：这条结局必须落库，哪怕任务在同一瞬间被取消。
	resumed, err := resumeRunningEvent(task)
	if err != nil {
		return tools.Result{}, err
	}
	if err := a.record(context.WithoutCancel(ctx), task, domain.Transition{
		To:       domain.TaskRunning,
		ToolCall: toolCall,
		Approval: approval,
		Proposal: proposal,
		Audit: []domain.AuditRecord{
			writeAudit(auditWriteApplied, toolCall, approval, change, "", applied, total),
		},
		Events: []domain.Event{resolved, appliedEvent, resumed},
	}); err != nil {
		return tools.Result{}, err
	}
	return tools.Result{Content: describeChange(change, applied, total)}, nil
}

// failChange 处理「批准了但写不进去」：审批仍然算已裁决，提案标 failed。
func (a *Agent) failChange(ctx context.Context, task domain.Task, toolCall *domain.ToolCall,
	approval *domain.Approval, proposal *domain.Proposal, resolved domain.Event,
	change *tools.Change, message string) (tools.Result, error) {

	proposal.Status = domain.ProposalFailed
	toolCall.Status = domain.ToolFailed
	rejected, err := rejectedEvent(task, proposal, message)
	if err != nil {
		return tools.Result{}, err
	}
	resumed, err := resumeRunningEvent(task)
	if err != nil {
		return tools.Result{}, err
	}
	if err := a.record(context.WithoutCancel(ctx), task, domain.Transition{
		To:       domain.TaskRunning,
		ToolCall: toolCall,
		Approval: approval,
		Proposal: proposal,
		Audit:    []domain.AuditRecord{writeAudit(auditWriteFailed, toolCall, approval, change, message, nil, 0)},
		Events:   []domain.Event{resolved, rejected, resumed},
	}); err != nil {
		return tools.Result{}, err
	}
	return tools.Result{Content: message + "；文件未被修改", IsError: true}, nil
}

// writeAudit 记录一次「已批准写入」的最终结局：落盘成功或失败。
//
// 为什么写操作也要进 audit 而不是只靠 proposal.* 事件：事件是会话内的，
// 审计是跨会话的事后追责依据；只读导出（jiaoag events）与 SQL 巡检都按
// audit 表提问「谁在什么时候改了哪个文件」，缺了这条就只能靠人读懂事件流。
// 未落盘的拒绝仍记 tool.denied，两者不重叠。
func writeAudit(action string, toolCall *domain.ToolCall, approval *domain.Approval,
	change *tools.Change, reason string, hunks []int, total int) domain.AuditRecord {

	detail := map[string]any{
		"path":      change.Path,
		"base_hash": change.BaseHash,
		"new_hash":  change.NewHash,
		"bytes":     len(change.NewContent),
		"decision":  string(approval.Decision),
	}
	if change.Root != "" {
		detail["root"] = change.Root
	}
	if reason != "" {
		detail["reason"] = reason
	}
	if len(hunks) > 0 {
		detail["hunks"] = hunks
		detail["total_hunks"] = total
		detail["partial"] = true
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		raw = nil
	}
	return domain.AuditRecord{
		Actor:      auditActor(approval.Source),
		Action:     action,
		ToolCallID: toolCall.ID,
		Detail:     raw,
	}
}

// expireApproval 把等不到裁决的审批收尾。调用时 ctx 已经失效，只能另起一个。
//
// 三条投影必须一起走：审批 expired、提案 stale、工具调用 canceled。
// 只写审批会让 tool_calls 永远停在 waiting_approval——回放和审计里会看到一次
// 「已准备、然后消失」的调用。
func (a *Agent) expireApproval(task domain.Task, toolCall *domain.ToolCall,
	approval *domain.Approval, proposal *domain.Proposal) error {

	approval.Decision = domain.DecisionExpired
	approval.Source = domain.SourceSystem
	approval.ResolvedAt = domain.Now()
	approval.Note = "任务已取消"

	proposal.Status = domain.ProposalStale
	toolCall.Status = domain.ToolCanceled
	toolCall.EndedAt = domain.Now()
	toolCall.Error = approval.Note

	ev, err := domain.NewEvent(domain.EventApprovalResolved, task.SessionID, task.ID,
		domain.ApprovalResolvedPayload{
			ApprovalID: approval.ID,
			Decision:   domain.DecisionExpired,
			Source:     domain.SourceSystem,
			Note:       approval.Note,
		})
	if err != nil {
		return err
	}
	// 提案的终态必须进事件日志：只改投影会让回放看到一条永远 pending 的提案。
	rejected, err := rejectedEvent(task, proposal, approval.Note)
	if err != nil {
		return err
	}
	// 这次调用没有结果就结束了：必须补一条 tool.result，否则历史里会留下
	// 一个没有回填的 tool_use，下一次请求直接失败。
	result, err := toolResultEvent(task, toolCall, domain.ToolCanceled, approval.Note+"，写入未发生")
	if err != nil {
		return err
	}
	// 审批已经结束，任务回到 running：finish 写终态时 From=running 才属实。
	resumed, err := resumeRunningEvent(task)
	if err != nil {
		return err
	}
	// 不跟随已取消的 ctx：否则这条收尾写入自己也写不进去。
	return a.record(context.WithoutCancel(context.Background()), task, domain.Transition{
		To:       domain.TaskRunning,
		ToolCall: toolCall,
		Approval: approval,
		Proposal: proposal,
		Events:   []domain.Event{ev, rejected, result, resumed},
	})
}

// rejectedDetail 是「这次调用没有发生」的审计事实：路径与原因。
// 没有路径的拒绝（例如策略拒绝执行没有可审内容的工具）不写空字段。
func rejectedDetail(path, reason string) json.RawMessage {
	detail := map[string]string{"reason": reason}
	if path != "" {
		detail["path"] = path
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return nil
	}
	return raw
}

// auditActor 把审批来源映射成审计的 actor：谁做的决定就记谁，
// 不能一律写成 user——策略拒绝与系统收尾都不是「用户拒绝了」。
func auditActor(source domain.ApprovalSource) string {
	if source == "" {
		return string(domain.SourceUser)
	}
	return string(source)
}

// rejectedEvent 记录「这次写入没有发生」以及落在哪种结局上。
func rejectedEvent(task domain.Task, p *domain.Proposal, reason string) (domain.Event, error) {
	return domain.NewEvent(domain.EventProposalRejected, task.SessionID, task.ID,
		domain.ProposalRejectedPayload{
			ProposalID: p.ID,
			Path:       p.Path,
			Status:     p.Status,
			Reason:     reason,
		})
}
