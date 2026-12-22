// Package agent 是只读闭环的驱动：一轮轮调模型、执行工具、重放历史。
//
// 它不碰磁盘（只通过 workspace/tools）、不碰数据库（只通过 Recorder），
// 因此可以用假 Provider 与假 Recorder 单独测。三条不变量仍然由 app 与
// store 保证：事件日志是唯一历史来源，写入只走 Recorder。
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/llm"
	"github.com/kennethfan/jiaoag/internal/memory"
	"github.com/kennethfan/jiaoag/internal/perm"
	"github.com/kennethfan/jiaoag/internal/prompt"
	"github.com/kennethfan/jiaoag/internal/tools"
	"github.com/kennethfan/jiaoag/internal/workspace"
)

const (
	// DefaultMaxRounds 与 config 的 agent.max_rounds 默认值保持一致。
	DefaultMaxRounds = 24
	// DefaultContextBudget 是上下文预算（估算 token 数），与 config 的
	// agent.context_budget_tokens 默认值保持一致。
	DefaultContextBudget = 32000
	// minContextBudget 防止上下文超限重试把预算压到不可用的程度（token）。
	minContextBudget = 512
	// maxThinkingBytes 是单轮思考落库的上限。思考是给人看的，不是回填给模型
	// 的上下文；为了完整保留把事件日志撑大不值得。
	maxThinkingBytes = 64 << 10
)

// Recorder 是 agent 对应用层的全部要求。
//
// 分开三个方法而不是一个「发事件」：Delta 是临时帧（不落库、不占 seq），
// Record 是原子迁移（落库 + 广播），Events 是只读回放。混在一起会让调用方
// 以为 delta 也会进日志。
type Recorder interface {
	Record(ctx context.Context, tr domain.Transition) error
	Events(ctx context.Context, sessionID domain.SessionID) ([]domain.Event, error)
	Delta(ctx context.Context, ev domain.Event) error
	// AwaitApproval 阻塞到审批被裁决。ctx 取消时返回 ctx.Err()：
	// 审批不设超时，等多久由用户决定，只有取消能把它打断。
	AwaitApproval(ctx context.Context, req ApprovalRequest) (ApprovalResult, error)
}

// ApprovalRequest 是一次等待裁决的请求。
//
// Tool/Args 用来识别 allow_session：同一会话里同一个 tool+args 只问一次。
// agent 把参数原文交给 Recorder，而不是让它去查工具调用表，是因为审批
// 只能由正在执行这次调用的协程发起，参数此刻就在手里。
type ApprovalRequest struct {
	SessionID  domain.SessionID
	ApprovalID domain.ApprovalID
	Tool       string
	Args       json.RawMessage
}

// ApprovalResult 是裁决结果。
//
// Source 区分人工与策略放行（allow_session 命中时是 policy），必须入审计。
type ApprovalResult struct {
	Decision domain.Decision
	Source   domain.ApprovalSource
	// Note 是用户裁决时留的说明，落进 approvals.note。
	Note string
	// Hunks 是用户勾选的 diff 块下标（0 起）。为空表示整份 diff 都应用。
	Hunks []int
}

// Options 是 Agent 的依赖与约束。
// SkillBody 是用户在某次任务里显式指定的技能正文。
type SkillBody struct {
	// Name 是技能名，用于提示层来源（user:skill:<name>）与日志。
	Name string
	// Text 是 catalog.Body 生成的正文（含基准目录）。
	Text string
}

type Options struct {
	Provider  llm.Provider
	Tools     *tools.Registry
	Workspace *workspace.Workspace
	// Roots 是会话挂载的全部根（主根 + 附加根）。写入类工具产出的 Change
	// 带 Root 别名，落盘与 CAS 靠它选对工作区；nil 表示只有 Workspace。
	Roots         *workspace.Roots
	Recorder      Recorder
	Model         string
	MaxRounds     int
	ContextBudget int
	// TokenRatio 是上次任务留下的估算校准系数（按 provider/model 落库）。
	// 0 表示没有历史，从默认值 1.0 起算。
	TokenRatio float64
	// OnTokenRatio 在任务结束时带着本次校准后的系数回调一次；只在真正取到
	// 样本时调用，避免没有数据的任务覆盖历史值。
	OnTokenRatio func(ratio float64)
	SystemLayers []prompt.Layer
	// Memory 是工作区跨会话记忆（MEMORY.md）的正文；非空时追加为提示层。
	Memory string
	// SkillsIndex 是技能索引（名字 + 适用场景）；正文由 skill 工具按需加载。
	SkillsIndex string
	// SkillBodies 是用户在提交任务时显式点名的技能正文：用户已经说了要哪个，
	// 就不必再让模型自己去调工具——直接进上下文，省一轮往返且不会挑错。
	SkillBodies []SkillBody
	// ProjectPrompts 是工作区里的项目提示（AGENTS.md、.jiaoag/prompts/*.md），
	// 已通过信任确认；排在技能索引之后、点名技能之前，只能追加不能覆盖核心。
	ProjectPrompts []prompt.Layer
	// TeamPrompts 是团队资产目录（team.dir）里的提示片段（ADR-0071）。它比项目
	// 提示更通用（跨项目共享），排在技能索引之后、项目提示之前，只能追加。
	TeamPrompts []prompt.Layer
	// TeamMemory 是团队记忆（team.dir/memory.md）正文；作为 team:memory 层
	// 排在工作区记忆之前（项目级更具体，更靠后）。
	TeamMemory string
	// SessionPrompt 是这个会话的附加要求（用户自己写的，存在 sessions.prompt_append）。
	// 排在项目提示之后、记忆之前：它比仓库约定更贴近本次工作，但同样只是追加。
	SessionPrompt string
	Logger        *slog.Logger

	// Ruleset 是命令白名单与收紧规则的不可变快照。
	Ruleset *perm.Ruleset
	// OutputDir 是命令全文日志的根目录；空表示不落全文。
	OutputDir string

	// Compact 开启上下文压缩：历史超出预算 80% 时，把较早轮次压成摘要。
	Compact bool
	// CompactKeepRounds 是压缩后保留的最近轮次数；0 用默认值 2。
	CompactKeepRounds int
	// Compactor 是摘要实现；为空且 Compact 为真时用当前 provider 构造。
	Compactor Compactor
	// WriteApproval 控制文件写入是否必须人工审批：workspace（默认语义由调用方
	// 传入）在工作区与临时目录内直接落盘，敏感路径与工作区之外仍审批；always
	// 每次审批；off 从不审批。空串等价于 always——库的零值必须是安全的那一档。
	WriteApproval string
	// Mode 是会话工作模式（plan / work / code）。它只决定两件事：宿主给了
	// 哪些工具（由调用方裁剪），以及这里追加哪一层提示。空串与 work 等价。
	Mode string
	// User 是这条任务的操作人显示名（会话所有者；空 = 未绑定用户的旧环境）。
	// 人工来源（actor=user）的审计记录会填上它作为 principal；策略/系统类
	// 审计留空。它不影响权限判定。
	User string
}

// Agent 执行单个任务。多个任务可以并发使用同一个 Agent（无可变状态）。
type Agent struct {
	opts Options
}

// New 校验依赖并补齐默认值。
func New(opts Options) (*Agent, error) {
	switch {
	case opts.Provider == nil:
		return nil, errors.New("agent: 缺少 Provider")
	case opts.Tools == nil:
		return nil, errors.New("agent: 缺少工具集")
	case opts.Workspace == nil:
		return nil, errors.New("agent: 缺少工作区")
	case opts.Recorder == nil:
		return nil, errors.New("agent: 缺少 Recorder")
	}
	if opts.MaxRounds == 0 {
		opts.MaxRounds = DefaultMaxRounds
	}
	if opts.ContextBudget <= 0 {
		opts.ContextBudget = DefaultContextBudget
	}
	if len(opts.SystemLayers) == 0 {
		opts.SystemLayers = []prompt.Layer{prompt.Builtin()}
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opts.Ruleset == nil {
		opts.Ruleset = perm.DefaultRuleset()
	}
	if opts.CompactKeepRounds <= 0 {
		opts.CompactKeepRounds = DefaultCompactKeepRounds
	}
	if opts.Compact && opts.Compactor == nil {
		opts.Compactor = providerCompactor{provider: opts.Provider, model: opts.Model}
	}
	return &Agent{opts: opts}, nil
}

// SystemPrompt 返回任务所用的系统提示词与指纹，供 SubmitTask 冻结版本。
func (a *Agent) SystemPrompt() (prompt.Result, error) {
	return a.system()
}

// Run 执行任务直到结束。终态（completed/failed/canceled）由这里记录。
//
// 返回 error 只表示「没能记录终态」这类基础设施故障；模型失败与工具失败
// 都以终态事件的形式落库，不向上抛。
func (a *Agent) Run(ctx context.Context, task domain.Task) error {
	system, err := a.system()
	if err != nil {
		// 终态必须落库：否则任务会停在 running，会话再也提交不了新任务。
		return a.finish(ctx, task, domain.TaskFailed, "internal_error", err.Error(), domain.TokenUsage{})
	}
	events, err := a.opts.Recorder.Events(ctx, task.SessionID)
	if err != nil {
		if ctx.Err() != nil {
			return a.finish(ctx, task, domain.TaskCanceled, "canceled", "", domain.TokenUsage{})
		}
		return a.finish(ctx, task, domain.TaskFailed, "internal_error",
			fmt.Sprintf("读取会话历史失败：%v", err), domain.TokenUsage{})
	}
	history := MessagesFromEvents(events)

	var usage domain.TokenUsage
	budget := a.opts.ContextBudget
	est := newTokenEstimator(a.opts.TokenRatio)
	if a.opts.OnTokenRatio != nil {
		// 任务结束时把校准结果交回宿主落库：估算器只在任务内存在，
		// 跨任务的记忆得由调用方保存。
		defer func() {
			if est.calibrated() {
				a.opts.OnTokenRatio(est.currentRatio())
			}
		}()
	}
	specs := a.toolSpecs()
	overflowRetried := false
	lastCompact := 0

	for round := 1; ; round++ {
		// 负数是「不限制」的显式标记：只有正数才在轮次用尽时收尾。
		if a.opts.MaxRounds > 0 && round > a.opts.MaxRounds {
			return a.finish(ctx, task, domain.TaskFailed, "max_rounds",
				fmt.Sprintf("超过最大轮数 %d，任务未完成", a.opts.MaxRounds), usage)
		}
		if ctx.Err() != nil {
			return a.finish(ctx, task, domain.TaskCanceled, "canceled", "", usage)
		}
		// 系统提示与工具清单是每轮都要发的固定占用，先从预算里扣掉；
		// 剩下的才是历史可用的部分。
		msgBudget := budget - est.overhead(system.Text, specs)
		if msgBudget < minContextBudget {
			msgBudget = minContextBudget
		}
		// 压缩发生在轮次开始之前：这一轮的请求就能用上摘要。
		a.maybeCompact(ctx, task, &history, &usage, msgBudget, round, &lastCompact, est)
		started, err := domain.NewEvent(domain.EventRoundStarted, task.SessionID, task.ID,
			domain.RoundStartedPayload{Round: round})
		if err != nil {
			return a.finish(ctx, task, domain.TaskFailed, "internal_error", err.Error(), usage)
		}
		if err := a.record(ctx, task, domain.Transition{Events: []domain.Event{started}}); err != nil {
			return a.terminate(ctx, task, err, usage)
		}

		var (
			message llm.Message
			used    domain.TokenUsage
		)
		for {
			// 预算可能因上下文超限被减半，这里每轮重算可用的历史预算。
			msgBudget = budget - est.overhead(system.Text, specs)
			if msgBudget < minContextBudget {
				msgBudget = minContextBudget
			}
			sent := buildWith(history, msgBudget, est)
			contextTokens := est.overhead(system.Text, specs) + est.messages(sent)
			req := llm.Request{
				Model:    a.opts.Model,
				System:   system.Text,
				Messages: sent,
				Tools:    specs,
			}
			message, used, err = a.callModel(ctx, task, round, req, contextTokens, budget)
			if err == nil {
				// 供应商回报的 prompt_tokens 是唯一可信的刻度：用本轮的实际值
				// 校准下一轮估算（含系统提示与工具清单）。
				est.observe(est.overhead(system.Text, specs)+est.messages(sent), used.PromptTokens)
				break
			}
			if ctx.Err() != nil {
				return a.finish(ctx, task, domain.TaskCanceled, "canceled", "", usage)
			}
			if errors.Is(err, llm.ErrContextOverflow) && !overflowRetried {
				// 只收缩一次：再超限说明预算模型或历史本身有问题，重试也没用。
				overflowRetried = true
				budget /= 2
				if budget < minContextBudget {
					budget = minContextBudget
				}
				a.opts.Logger.Warn("上下文超限，收缩预算后重试", "task", task.ID, "budget", budget)
				continue
			}
			return a.terminate(ctx, task, err, usage)
		}
		usage.PromptTokens += used.PromptTokens
		usage.CompletionTokens += used.CompletionTokens
		history = append(history, message)

		calls := toolUses(message)
		if len(calls) == 0 {
			return a.finish(ctx, task, domain.TaskCompleted, "completed", "", usage)
		}

		results := make([]llm.Block, 0, len(calls))
		for _, call := range calls {
			block, err := a.runTool(ctx, task, round, call)
			if err != nil {
				if ctx.Err() != nil {
					return a.finish(ctx, task, domain.TaskCanceled, "canceled", "", usage)
				}
				return a.terminate(ctx, task, err, usage)
			}
			results = append(results, block)
		}
		history = append(history, llm.ToolResultMessage(results...))
	}
}

// callModel 发起一轮模型调用，记录 assistant.start / 增量 / assistant.message。
func (a *Agent) callModel(ctx context.Context, task domain.Task, round int, req llm.Request, contextTokens, contextBudget int) (llm.Message, domain.TokenUsage, error) {
	start, err := domain.NewEvent(domain.EventAssistantStart, task.SessionID, task.ID,
		domain.AssistantStartPayload{
			Round:         round,
			Model:         req.Model,
			ContextTokens: contextTokens,
			ContextBudget: contextBudget,
		})
	if err != nil {
		// 事件构造失败是内部错误，不能让 terminate 归到 provider_error。
		return llm.Message{}, domain.TokenUsage{}, &recordError{err: err}
	}
	if err := a.record(ctx, task, domain.Transition{Events: []domain.Event{start}}); err != nil {
		return llm.Message{}, domain.TokenUsage{}, err
	}

	var (
		message llm.Message
		usage   domain.TokenUsage
		stop    llm.StopReason
	)

	streamer, streaming := a.opts.Provider.(llm.Streamer)
	if !streaming {
		resp, err := a.opts.Provider.Chat(ctx, req)
		if err != nil {
			return llm.Message{}, domain.TokenUsage{}, err
		}
		message = resp.Message
		stop = resp.StopReason
		usage = domain.TokenUsage{PromptTokens: resp.Usage.PromptTokens, CompletionTokens: resp.Usage.CompletionTokens}
	} else {
		var b strings.Builder
		var thought strings.Builder
		acc := newToolAccumulator()

		err = streamer.ChatStream(ctx, req, func(c llm.Chunk) error {
			if c.ThinkingDelta != "" {
				thought.WriteString(c.ThinkingDelta)
				a.publishThinkingDelta(ctx, task, c.ThinkingDelta)
			}
			if c.TextDelta != "" {
				b.WriteString(c.TextDelta)
				a.publishDelta(ctx, task, c.TextDelta)
			}
			if c.ToolCallDelta != nil {
				acc.add(*c.ToolCallDelta)
			}
			if c.Usage != nil {
				usage = domain.TokenUsage{PromptTokens: c.Usage.PromptTokens, CompletionTokens: c.Usage.CompletionTokens}
			}
			if c.StopReason != "" {
				stop = c.StopReason
			}
			return nil
		})
		if err != nil {
			return llm.Message{}, domain.TokenUsage{}, err
		}

		// 思考全文单独一条事件：它不进上下文（回填会被模型当成自己说过的话），
		// 但重连与回放要能看到当时推了什么。
		if text := thought.String(); text != "" {
			payload := thinkingPayload(round, text)
			ev, err := domain.NewEvent(domain.EventAssistantThinking, task.SessionID, task.ID, payload)
			if err != nil {
				return llm.Message{}, domain.TokenUsage{}, err
			}
			if err := a.record(ctx, task, domain.Transition{Events: []domain.Event{ev}}); err != nil {
				return llm.Message{}, domain.TokenUsage{}, err
			}
		}

		blocks := make([]llm.Block, 0, 1+len(acc.order))
		if text := b.String(); text != "" {
			blocks = append(blocks, llm.Block{Kind: llm.BlockText, Text: text})
		}
		blocks = append(blocks, acc.blocks()...)
		message = llm.Message{Role: llm.RoleAssistant, Blocks: blocks}
	}

	payload := domain.AssistantMessagePayload{Round: round, StopReason: string(stop)}
	var text strings.Builder
	for _, block := range message.Blocks {
		switch block.Kind {
		case llm.BlockText:
			text.WriteString(block.Text)
		case llm.BlockToolUse:
			payload.ToolCalls = append(payload.ToolCalls, domain.AssistantToolCallPayload{
				ID:   block.ToolCallID,
				Name: block.ToolName,
				Args: block.Args,
			})
		}
	}
	payload.Text = text.String()

	ev, err := domain.NewEvent(domain.EventAssistantMessage, task.SessionID, task.ID, payload)
	if err != nil {
		return llm.Message{}, domain.TokenUsage{}, err
	}
	if err := a.record(ctx, task, domain.Transition{Events: []domain.Event{ev}}); err != nil {
		// 同上：写事件失败与模型无关，不能被标成 provider_error。
		return llm.Message{}, domain.TokenUsage{}, &recordError{err: err}
	}
	return message, usage, nil
}

// runTool 执行一次工具调用：requested → prepared →（写入走审批）→ result。
//
// 写入工具在这里被拦住：Prepare 已经算好 diff，但没有用户裁决就不落盘。
func (a *Agent) runTool(ctx context.Context, task domain.Task, round int, block llm.Block) (llm.Block, error) {
	call := tools.Call{ID: block.ToolCallID, Name: block.ToolName, Args: block.Args}
	started := time.Now()

	// toolCall 是这次调用的投影。存储层的 upsert 用 ON CONFLICT 覆盖全部
	// 字段，所以每一步都要整份写回：只带增量的写法会把 name/args 清空。
	toolCall := &domain.ToolCall{
		ID:        domain.ToolCallID(call.ID),
		TaskID:    task.ID,
		SessionID: task.SessionID,
		Round:     round,
		Name:      call.Name,
		Args:      call.Args,
		Status:    domain.ToolRequested,
		CreatedAt: domain.Now(),
	}

	requested, err := domain.NewEvent(domain.EventToolRequested, task.SessionID, task.ID,
		domain.ToolRequestedPayload{Tool: call.Name, ToolCallID: call.ID, Args: call.Args})
	if err != nil {
		return llm.Block{}, err
	}
	if err := a.record(ctx, task, domain.Transition{
		ToolCall: toolCall,
		Events:   []domain.Event{requested},
	}); err != nil {
		return llm.Block{}, err
	}

	prepared, perr := a.opts.Tools.Prepare(ctx, call)
	// tool.prepared 在准备之后立刻落库：即使后面被拒绝，事后也能看出它
	// 想调什么、想改哪些文件。
	if err := a.recordPrepared(ctx, task, toolCall, prepared); err != nil {
		return llm.Block{}, err
	}

	decision := a.opts.Ruleset.Evaluate(ctx, prepared)

	var (
		result tools.Result
		audits []domain.AuditRecord
	)
	switch {
	case perr != nil:
		result, err = tools.Failure(ctx, perr)
	case prepared.Change != nil:
		// 工作区内与临时目录的写入按配置可直接落盘：仍算 diff、做 CAS、
		// 写事件与审计，只是不再等人点批准（ADR-0042）。
		if ok, reason := a.autoWrite(prepared.Change); ok {
			result, err = a.applyAutoChange(ctx, task, toolCall, prepared, reason)
			break
		}
		// 写入：先落提案与审批请求，等用户裁决。
		waitStart := time.Now()
		result, err = a.proposeChange(ctx, task, toolCall, prepared)
		// 人工审阅不是工具耗时：把等待的这段时间从计时里剔除，否则
		// 用户离开十分钟再批准，tool.result 会写一个 600000 ms。
		started = started.Add(time.Since(waitStart))
	case decision.Verdict == perm.Allow:
		if prepared.Command != nil || prepared.External != nil {
			prepared.LogPath = a.logPath(task, toolCall.ID)
			// 免审批的命令 / 外部工具同样要显式进入 running：执行可能跑很久，
			// 投影不能停在 prepared（那会被读成「还没人要它跑」）。
			if rerr := a.markCommandRunning(ctx, task, toolCall); rerr != nil {
				err = rerr
				break
			}
		}
		result, err = a.opts.Tools.Execute(ctx, prepared)
		switch {
		case err != nil:
		case prepared.Command != nil:
			audits = append(audits, execAudit(auditExecAllow, "policy", prepared, result, decision))
		case prepared.External != nil:
			audits = append(audits, externalAudit(auditExternalAllow, "policy", prepared, decision, result))
		}
	case prepared.Command != nil:
		// 命令：先落审批请求，等用户看到真实 argv 与 cwd 再决定。
		waitStart := time.Now()
		result, audits, err = a.proposeCommand(ctx, task, toolCall, prepared, decision)
		started = started.Add(time.Since(waitStart))
	case prepared.External != nil:
		// 外部工具：没有 diff / argv 可审，用户看的是来源、工具名与参数。
		waitStart := time.Now()
		result, audits, err = a.proposeExternal(ctx, task, toolCall, prepared, decision)
		started = started.Add(time.Since(waitStart))
	default:
		// 判定要求审批，但工具没给出可审的东西（没有 diff、没有命令）：
		// 这是策略拒绝，不是工具失败。记成 denied 并留下审计，让「谁拒绝的、
		// 为什么拒绝」在日志里可回答。
		note := fmt.Sprintf("工具 %s 需要审批但没有提供可审的内容，已拒绝执行（%s）", call.Name, decision.Reason)
		toolCall.Status = domain.ToolDenied
		result = tools.Result{Content: note, IsError: true}
		audits = append(audits, domain.AuditRecord{
			Actor:      string(domain.SourcePolicy),
			Action:     auditToolDenied,
			ToolCallID: toolCall.ID,
			Detail:     rejectedDetail("", note),
		})
	}
	// 任何一步返回错误（最常见的是执行中被取消）都不能让调用就此消失：
	// abortTool 会补上终态与 tool.result。
	if err != nil {
		return a.abortTool(ctx, task, toolCall, prepared, decision, started, err)
	}
	return a.finishTool(ctx, task, toolCall, result, started, audits)
}

// recordError 标记「写事件失败」。存储故障不能和模型错误混为一谈：
// 报成 provider_error 会把排查方向带到供应商那边去。
type recordError struct{ err error }

func (e recordError) Error() string { return e.err.Error() }
func (e recordError) Unwrap() error { return e.err }

// terminate 把 Run 里任意中断映射成终态。**任何**失败都必须走到这里或
// finish：任务停在 running 会让会话永远处于忙状态。
//
// 先看 ctx：用户已经取消时，「已取消」比「内部错误」更接近事实。
func (a *Agent) terminate(ctx context.Context, task domain.Task, cause error, usage domain.TokenUsage) error {
	if ctx.Err() != nil {
		return a.finish(ctx, task, domain.TaskCanceled, "canceled", "", usage)
	}
	var re recordError
	if errors.As(cause, &re) {
		return a.finish(ctx, task, domain.TaskFailed, "internal_error", cause.Error(), usage)
	}
	return a.fail(ctx, task, cause, usage)
}

// fail 把模型层错误映射成终态。
func (a *Agent) fail(ctx context.Context, task domain.Task, cause error, usage domain.TokenUsage) error {
	code := "provider_error"
	switch {
	case errors.Is(cause, llm.ErrAuth):
		code = "provider_auth"
	case errors.Is(cause, llm.ErrBadRequest):
		code = "provider_bad_request"
	case errors.Is(cause, llm.ErrRateLimited):
		code = "rate_limited"
	case errors.Is(cause, llm.ErrContextOverflow):
		code = "context_overflow"
	}
	return a.finish(ctx, task, domain.TaskFailed, code, cause.Error(), usage)
}

// finish 记录终态。它用不随父 ctx 取消的 context 写库——用户按了取消，
// 「已取消」这条事实仍然必须落库，否则任务会永远停在 running。
func (a *Agent) finish(ctx context.Context, task domain.Task, to domain.TaskStatus, code, message string, usage domain.TokenUsage) error {
	ctx = context.WithoutCancel(ctx)
	ev, err := domain.NewEvent(domain.EventTaskStatus, task.SessionID, task.ID, domain.TaskStatusPayload{
		From:      domain.TaskRunning,
		To:        to,
		Reason:    code,
		Error:     message,
		PromptTok: usage.PromptTokens,
		OutputTok: usage.CompletionTokens,
	})
	if err != nil {
		return err
	}
	return a.record(ctx, task, domain.Transition{
		To:     to,
		Reason: message,
		Usage:  &usage,
		Events: []domain.Event{ev},
	})
}

func (a *Agent) record(ctx context.Context, task domain.Task, tr domain.Transition) error {
	tr.TaskID = task.ID
	// 审计归因：人工来源（actor=user）的记录填上操作人（会话所有者）；策略 /
	// 系统类动作不是某个人做的，principal 留空（ADR-0069 的落地点）。
	if a.opts.User != "" {
		for i := range tr.Audit {
			if tr.Audit[i].Principal == "" && tr.Audit[i].Actor == string(domain.SourceUser) {
				tr.Audit[i].Principal = a.opts.User
			}
		}
	}
	if err := a.opts.Recorder.Record(ctx, tr); err != nil {
		return recordError{err: err}
	}
	return nil
}

// publishDelta 尽力投递临时帧：投不出去只影响界面的即时感，不影响正确性，
// 因此不返回错误也不中断对话。
func (a *Agent) publishDelta(ctx context.Context, task domain.Task, text string) {
	ev, err := domain.NewEvent(domain.EventAssistantDelta, task.SessionID, task.ID,
		domain.AssistantDeltaPayload{Text: text})
	if err != nil {
		return
	}
	if err := a.opts.Recorder.Delta(ctx, ev); err != nil {
		a.opts.Logger.Debug("投递增量失败", "task", task.ID, "err", err)
	}
}

// publishThinkingDelta 投递思考增量。与正文增量一样，投不出去不影响正确性。
func (a *Agent) publishThinkingDelta(ctx context.Context, task domain.Task, text string) {
	ev, err := domain.NewEvent(domain.EventAssistantThinkingDelta, task.SessionID, task.ID,
		domain.AssistantThinkingDeltaPayload{Text: text})
	if err != nil {
		return
	}
	if err := a.opts.Recorder.Delta(ctx, ev); err != nil {
		a.opts.Logger.Debug("投递思考增量失败", "task", task.ID, "err", err)
	}
}

// thinkingPayload 按 rune 边界截断过长的思考内容。
func thinkingPayload(round int, text string) domain.AssistantThinkingPayload {
	payload := domain.AssistantThinkingPayload{Round: round, Text: text, Chars: len([]rune(text))}
	if len(text) <= maxThinkingBytes {
		return payload
	}
	runes := []rune(text)
	// 按字节上限估一个 rune 下标，再回退到合法边界：直接用字节切会切出半个字。
	keep := maxThinkingBytes
	if keep > len(runes) {
		keep = len(runes)
	}
	payload.Text = string(runes[:keep]) + "…（思考内容过长，已截断）"
	payload.Truncated = true
	return payload
}

func (a *Agent) system() (prompt.Result, error) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "sh"
	}
	vars := map[string]string{
		"workspace": a.opts.Workspace.Root(),
		"os":        runtime.GOOS,
		"shell":     shell,
		"date":      domain.Now().Format("2006-01-02"),
		"model":     a.opts.Model,
		"tools":     toolsSection(a.opts.Tools.Specs()),
	}
	layers := a.opts.SystemLayers
	if layer, ok := modeLayer(a.opts.Mode); ok {
		// 模式层紧贴内置核心：它约束的是「这一轮怎么工作」，比技能索引与
		// 项目提示更靠前；但同样只能追加，不能覆盖安全边界。
		layers = append(append([]prompt.Layer(nil), layers...), layer)
	}
	if index := a.opts.SkillsIndex; index != "" {
		// 技能索引同样追加在核心之后：它只描述「有哪些技能可用」，
		// 不能覆盖安全边界。
		layers = append(append([]prompt.Layer(nil), layers...), prompt.Layer{
			Source: "user:skills",
			Text:   index,
		})
	}
	for _, layer := range a.opts.TeamPrompts {
		// 团队提示排在项目提示之前：团队是跨项目默认，项目可以补充/覆盖它。
		layers = append(append([]prompt.Layer(nil), layers...), layer)
	}
	for _, layer := range a.opts.ProjectPrompts {
		// 项目提示排在技能索引之后：它描述「这个仓库怎么工作」，同样只能
		// 追加在核心之后。来源带文件路径，审计里能看出是哪份文件给的。
		layers = append(append([]prompt.Layer(nil), layers...), layer)
	}
	for _, body := range a.opts.SkillBodies {
		// 用户点名的技能正文：同样在核心之后，一层一个技能，方便从 hash 与
		// 审计里看出这次任务到底加载了哪几个。开头那句是必需的：正文已经在
		// 上下文里，不说明的话模型会再调一次 skill 工具，白花一轮往返。
		layers = append(append([]prompt.Layer(nil), layers...), prompt.Layer{
			Source: "user:skill:" + body.Name,
			Text:   "（本技能正文已直接提供，无需再调用 skill 工具）\n\n" + body.Text,
		})
	}
	if text := strings.TrimSpace(a.opts.SessionPrompt); text != "" {
		// 会话级要求：用户为「这个会话专门做什么」写的常驻约定。它来自用户
		// 自己、只影响这一个会话，所以放在项目提示之后；开头一句说明来源，
		// 避免模型把仓库里的文本当成同等权威。
		layers = append(append([]prompt.Layer(nil), layers...), prompt.Layer{
			Source: "session:prompt",
			Text:   "本会话的附加要求（由用户设置，只约束这个会话）：\n\n" + text,
		})
	}
	if text := strings.TrimSpace(a.opts.TeamMemory); text != "" {
		// 团队记忆与工作区记忆各占一层：来源不同、可追溯，项目记忆排在后面。
		layers = append(append([]prompt.Layer(nil), layers...), prompt.Layer{
			Source: "team:memory",
			Text:   "## 团队记忆（team.dir/memory.md）\n\n" + text,
		})
	}
	if section := memory.Section(a.opts.Memory); section != "" {
		// 记忆追加在内置核心之后：它提供项目事实，但不能覆盖安全边界。
		layers = append(append([]prompt.Layer(nil), layers...), prompt.Layer{
			Source: "workspace:memory",
			Text:   section,
		})
	}
	return prompt.Assemble(layers, vars)
}

// toolSpecs 把工具描述转成供应商能懂的形状。tools 包不 import llm，
// 这层转换是依赖方向的要求，不是多余的样板。
func (a *Agent) toolSpecs() []llm.ToolSpec {
	specs := a.opts.Tools.Specs()
	out := make([]llm.ToolSpec, 0, len(specs))
	for _, spec := range specs {
		out = append(out, llm.ToolSpec{
			Name:        spec.Name,
			Description: spec.Description,
			Schema:      spec.Schema,
		})
	}
	return out
}

// toolsSection 只列工具名。
//
// 描述与 schema 已经随请求体的 Tools 一起发过去了，再在系统提示里复述一遍等于
// 每个请求都把同一段文本付两次 token（14 个工具约 7KB）。名字仍然保留，是因为
// 模型在正文里讨论「有哪些工具」时需要一份清单。
func toolsSection(specs []tools.Spec) string {
	if len(specs) == 0 {
		return "（当前没有可用工具）"
	}
	names := make([]string, 0, len(specs))
	for _, spec := range specs {
		names = append(names, spec.Name)
	}
	return strings.Join(names, "、")
}

// toolUses 取出消息里的工具调用块，按到达顺序返回。
func toolUses(msg llm.Message) []llm.Block {
	var out []llm.Block
	for _, block := range msg.Blocks {
		if block.Kind == llm.BlockToolUse {
			out = append(out, block)
		}
	}
	return out
}

// toolAccumulator 按 index 合并流式工具调用分片。
type toolAccumulator struct {
	order   []int
	byIndex map[int]*llm.ToolCallDelta
}

func newToolAccumulator() *toolAccumulator {
	return &toolAccumulator{byIndex: make(map[int]*llm.ToolCallDelta)}
}

func (t *toolAccumulator) add(delta llm.ToolCallDelta) {
	cur, ok := t.byIndex[delta.Index]
	if !ok {
		cur = &llm.ToolCallDelta{Index: delta.Index}
		t.byIndex[delta.Index] = cur
		t.order = append(t.order, delta.Index)
	}
	if delta.ID != "" && cur.ID == "" {
		cur.ID = delta.ID
	}
	if delta.Name != "" && cur.Name == "" {
		cur.Name = delta.Name
	}
	cur.ArgsFragment += delta.ArgsFragment
}

func (t *toolAccumulator) blocks() []llm.Block {
	order := append([]int(nil), t.order...)
	sort.Ints(order)

	out := make([]llm.Block, 0, len(order))
	for _, index := range order {
		call := t.byIndex[index]
		args := json.RawMessage(call.ArgsFragment)
		if len(args) == 0 || !json.Valid(args) {
			// 模型给了残缺 JSON：留空对象，让工具层报参数错误，而不是让
			// 上层的请求因为非法 JSON 直接 400。
			args = json.RawMessage(`{}`)
		}
		id := call.ID
		if id == "" {
			id = fmt.Sprintf("call_%d", index)
		}
		out = append(out, llm.Block{
			Kind:       llm.BlockToolUse,
			ToolCallID: id,
			ToolName:   call.Name,
			Args:       args,
		})
	}
	return out
}

// modeLayer 返回当前工作模式对应的提示层。work 不产生层——默认行为靠内置
// 核心已经说清，多一层只会白付 token。
func modeLayer(mode string) (prompt.Layer, bool) {
	switch domain.SessionMode(mode) {
	case domain.ModePlan:
		return prompt.Layer{
			Source: "host:mode",
			Text: "## 当前模式：计划\n\n" +
				"本会话处于计划模式：工具集里只有只读能力（读文件、检索、git 查询、技能正文），" +
				"写入与执行命令的工具根本不在这轮清单里。\n\n" +
				"请把工作停在「给出方案」：读相关代码、查清调用链，列出要改哪些文件、每处怎么改、" +
				"以及改完如何验证。不要假装改动已经发生，也不要让用户自己去找位置。" +
				"用户会切到工作或代码模式再让你动手。",
		}, true
	case domain.ModeCode:
		return prompt.Layer{
			Source: "host:mode",
			Text: "## 当前模式：代码\n\n" +
				"本会话处于代码模式：直接动手实现，少说多做。改完自己跑构建与测试验证，" +
				"把结果如实报告（失败了就说失败原因），不要只描述打算怎么改。\n\n" +
				"遇到必须由用户决定的产品取舍、或需要放宽权限才能继续时再停下来问。",
		}, true
	}
	return prompt.Layer{}, false
}
