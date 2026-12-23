package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"github.com/kennethfan/jiaoag/internal/agent"
	"github.com/kennethfan/jiaoag/internal/domain"
	execpkg "github.com/kennethfan/jiaoag/internal/exec"
	"github.com/kennethfan/jiaoag/internal/llm"
	mcppkg "github.com/kennethfan/jiaoag/internal/mcp"
	"github.com/kennethfan/jiaoag/internal/perm"
	"github.com/kennethfan/jiaoag/internal/project"
	"github.com/kennethfan/jiaoag/internal/skills"
	"github.com/kennethfan/jiaoag/internal/tools"
	"github.com/kennethfan/jiaoag/internal/workspace"
)

// RuntimeDeps 是执行任务所需的外部依赖。
//
// Provider 由调用方按会话配置构造：app 不认识配置文件，也不该认识。
type RuntimeDeps struct {
	// RuntimeID 是本运行时的唯一标识（host:pid:start），用于任务占位与租约。
	RuntimeID string
	Provider  func(sess domain.Session) (llm.Provider, string, error)
	// DefaultProvider 是会话没指定供应商时的名字，只用于给上下文估算
	// 系数分键（provider/model），不参与供应商构造。
	DefaultProvider string
	// Tools 按会话工作区构造工具集：工具绑定具体根目录，不能全局复用。
	// env 携带执行后端、输出目录与 tool_call_id 反查，由 app 统一注入。
	Tools       func(ws *workspace.Workspace, env tools.RuntimeEnv) (*tools.Registry, error)
	Backend     execpkg.Backend
	Ruleset     *perm.Ruleset
	OutputDir   string
	ExecTimeout time.Duration
	// Limits 是单条命令的资源上限；零值表示不限制。
	Limits execpkg.Limits
	// MaxConcurrentTasks 是跨会话同时执行的任务数上限；0 表示不限。
	MaxConcurrentTasks int
	// MaxQueueDepth 是单会话排队任务数上限；0 表示不限。
	MaxQueueDepth int
	MaxRounds     int
	ContextBudget int
	// ContextCompact 开启自动上下文压缩（agent.context_compact: auto）。
	ContextCompact bool
	// ResumeQueued 开启重启后续跑排队任务（agent.resume_queued，默认开）。
	ResumeQueued bool
	// ApprovalTTL 是 allow_session 授权的有效期；0 用 DefaultApprovalTTL。
	ApprovalTTL time.Duration
	// Procs 登记 run_command background=true 启动的进程；宿主负责关闭时收尾。
	Procs *execpkg.ProcTable
	// WriteApproval 控制文件写入是否必须人工审批：workspace（默认）在工作区
	// 与临时目录内直接落盘，敏感路径与工作区之外仍审批；always 每次审批；
	// off 从不审批。空串等价于 always，库的零值必须是安全的那一档。
	WriteApproval string
	// Memory 开启跨会话项目记忆：注入 MEMORY.md，并注册 remember 工具。
	Memory bool
	// SkillDirs 是技能包目录（`~` 已展开的写法或工作区相对路径）；非空时
	// 把索引注入系统提示并注册 skill 工具。
	SkillDirs []string
	// TeamDir 是团队资产目录（team.dir，已展开）；空表示未配置。
	TeamDir string
	// Notify 是提交后的旁路回调（webhook 通知）；nil 表示不发通知。
	Notify func(domain.Event)
	// ProjectMode 控制工作区级扩展（AGENTS.md、.jiaoag/、.agents/skills）：
	// ask 需确认（默认）、auto 直接生效、off 完全忽略。
	ProjectMode string
	// MCPServers 报告该工作区配置的 MCP server 与运行状态；不主动启动进程。
	// 未配置 MCP 时可以为 nil，/mcp 面板据此显示空列表。
	MCPServers func(root string, extra []mcppkg.Server) []mcppkg.ServerStatus
	Logger     *slog.Logger
}

// taskRun 是一个运行中任务的句柄。
type taskRun struct {
	taskID domain.TaskID
	cancel context.CancelFunc
	done   chan struct{}
}

// ConfigureRuntime 打开任务执行。未配置时 SubmitTask 只入队不执行（M1 语义），
// 这让存储层与协议测试不必构造模型依赖。
func (a *App) ConfigureRuntime(deps RuntimeDeps) error {
	switch {
	case deps.Provider == nil:
		return errors.New("app: 缺少供应商构造函数")
	case deps.Tools == nil:
		return errors.New("app: 缺少工具集")
	}
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.DiscardHandler)
	}
	if deps.Ruleset == nil {
		// agent 会退到内置规则集；这里显式补上，保证 extensions_digest 里
		// 始终有规则版本，而不是一种「看起来没规则」的指纹。
		deps.Ruleset = perm.DefaultRuleset()
	}
	a.runtimeMu.Lock()
	a.runtime = &deps
	// 全局限流与队列上限随运行时配置一起生效。slots 为 nil 表示不限并发。
	a.maxQueueDepth = deps.MaxQueueDepth
	a.notify = deps.Notify
	if deps.MaxConcurrentTasks > 0 {
		a.slots = make(chan struct{}, deps.MaxConcurrentTasks)
	}
	a.resumeQueued = deps.ResumeQueued
	a.owner = deps.RuntimeID
	// 后台进程表由宿主创建、按会话隔离；这里只保存引用，关闭时统一收掉。
	a.procs = deps.Procs
	// allow_session 的授权落库并带过期（ADR-0030）：重启后仍然生效，但不会
	// 变成永久豁免。TTL 在启动时定死，运行中改配置需要重启。
	a.sessionApprovalTTL = deps.ApprovalTTL
	// 上一次进程留下的待审批永远等不到裁决（v1 不自动续跑），启动时先清掉。
	// 放在这里而不是 New：清理要写库，而 New 返回不了错误。
	if err := a.ExpirePendingApprovals(context.Background()); err != nil {
		a.runtimeMu.Unlock()
		return fmt.Errorf("app: 清理遗留审批: %w", err)
	}
	// 没有审批行的遗留状态（崩溃时正在跑的只读工具、刚 prepared 就断掉的调用、
	// 等模型输出的任务）上一步清理不到，必须单独收尾。开启续跑时，其中的
	// queued 任务会被跳过，留给下面的 resumeQueuedTasks 重新拉起。
	if err := a.ReapUnfinished(context.Background(), deps.Logger); err != nil {
		a.runtimeMu.Unlock()
		return fmt.Errorf("app: 收尾遗留状态: %w", err)
	}
	// 清理之后再查一致性：ReapUnfinished 已把「已裁决但缺结果」的调用补成
	// canceled（结果未知），此时还剩下的缺口说明补写本身没成功。
	// 只报告不修复：那次调用到底跑没跑已经无从判断，再补一个猜的 status
	// 只会把问题藏起来，而这是审计最不能接受的。
	gaps, err := a.CheckApprovalConsistency(context.Background())
	if err != nil {
		a.runtimeMu.Unlock()
		return fmt.Errorf("app: 检查审批一致性: %w", err)
	}
	for _, ap := range gaps {
		deps.Logger.Warn("审批已裁决但缺少工具结果",
			"approval", ap.ID, "task", ap.TaskID, "tool_call", ap.ToolCallID,
			"decision", ap.Decision, "source", ap.Source)
	}
	a.runtimeMu.Unlock()

	// 恢复要在锁外做：newAgent 会读工作区、构造供应商（可能读密钥文件），
	// 不能占着 runtimeMu 让所有会话一起等启动。
	if deps.ResumeQueued {
		if err := a.resumeQueuedTasks(context.Background(), &deps); err != nil {
			return err
		}
	}
	// 恢复之后再点名：此刻还停在 queued、又不在内存队列里的任务不会自己跑，
	// 必须让人看见。空闲退出按内存判断，这类行不再拖住服务端。
	a.warnOrphanQueued(context.Background(), deps.Logger)
	// 续租、接管过期租约、给等槽的会话补位。
	a.startMaintenance()
	return nil
}

// currentRuntime 返回执行依赖快照。依赖在 ConfigureRuntime 之后不再变化，
// 因此在锁外使用快照是安全的。
func (a *App) currentRuntime() *RuntimeDeps {
	a.runtimeMu.Lock()
	defer a.runtimeMu.Unlock()
	return a.runtime
}

// newAgent 按会话配置构造本次任务用的 agent，并顺带算出提示词与扩展指纹。
//
// deps 由调用方在锁外传入：本函数要读工作区、构造供应商（可能读密钥文件），
// 不能占用 runtimeMu。requested 是用户在提交时显式点名的技能名：名字不存在
// 直接报错，不静默降级——用户点了「用 grilling」，结果安静没加载，比失败更糟。
func (a *App) newAgent(sess domain.Session, deps *RuntimeDeps, requested []string) (*agent.Agent, string, string, error) {
	ws, err := workspace.New(sess.Workspace)
	if err != nil {
		return nil, "", "", err
	}
	// 附加根只读（ADR-0036）：这里只负责把别名映射到目录，权限在工具层。
	var roots *workspace.Roots
	if len(sess.Roots) > 0 {
		extras := make([]workspace.NamedRoot, 0, len(sess.Roots))
		for _, r := range sess.Roots {
			extras = append(extras, workspace.NamedRoot{Alias: r.Alias, Path: r.Path})
		}
		roots, err = workspace.NewRoots(ws, extras)
		if err != nil {
			return nil, "", "", err
		}
	}
	// 项目级扩展来自仓库，可能不是自己写的：未确认时整体跳过（ADR-0025）。
	// 主根与附加根一起发现、一起确认（ADR-0055）。
	proj := a.loadProject(ws.Root(), sess.Roots, deps)
	// 团队资产（team.dir）是本机配置的可信目录，不需要交互确认（ADR-0071）；
	// 加载出错只告警并尽量用能读的部分，不让任务失败。
	teamAssets := loadTeam(deps.TeamDir, deps.Logger)
	// 技能是增强不是前提：目录读不了就只是没有技能可用。
	// 优先级：机器级 < 团队 < 项目（后加载者胜，见 skills.Load）。
	var catalog *skills.Catalog
	if dirs := joinProjectSkillDirs(appendTeamSkillDirs(deps.SkillDirs, teamAssets), proj); len(dirs) > 0 {
		loaded, errs := skills.Load(dirs, ws.Root())
		for _, err := range errs {
			deps.Logger.Warn("加载技能失败，已跳过", "error", err)
		}
		if loaded.Len() > 0 {
			catalog = loaded
			deps.Logger.Debug("技能已加载", "count", loaded.Len())
		}
	}
	bodies, err := resolveSkillBodies(catalog, requested)
	if err != nil {
		return nil, "", "", err
	}
	registry, err := deps.Tools(ws, tools.RuntimeEnv{
		Roots:          roots,
		Skills:         catalog,
		ProjectServers: projectServers(proj),
		Backend:        deps.Backend,
		OutputDir:      deps.OutputDir,
		SessionID:      string(sess.ID),
		Timeout:        deps.ExecTimeout,
		Limits:         deps.Limits,
		OutputPath:     a.outputPath,
		Procs:          deps.Procs,
		Mode:           string(sess.Mode),
	})
	if err != nil {
		return nil, "", "", err
	}
	provider, model, err := deps.Provider(sess)
	if err != nil {
		return nil, "", "", err
	}
	// 估算系数按 provider/model 跨任务复用：首轮就用得上历史校准，
	// 中文与代码这类偏差大的内容不再每次都从 1.0 起算。
	ratioKey := tokenRatioKey(sess.Provider, deps.DefaultProvider, model)
	initialRatio, err := a.store.TokenRatio(context.Background(), ratioKey)
	if err != nil {
		deps.Logger.Warn("读取上下文估算系数失败，按默认值起算", "key", ratioKey, "error", err)
	}
	// 记忆是增强不是前提：读不到就当没有，任务照跑。附加根的记忆只在项目级
	// 扩展被加载时参与，见 loadMemory 的注释。
	var memoryText string
	if deps.Memory {
		sites := []project.Site{{Project: &project.Project{Root: ws.Root()}}}
		if proj != nil {
			sites = proj.Sites
		}
		memoryText = loadMemory(sites, proj == nil, deps.Logger)
	}
	ag, err := agent.New(agent.Options{
		Provider:       provider,
		Tools:          registry,
		Workspace:      ws,
		Roots:          roots,
		Recorder:       a,
		Model:          model,
		Memory:         memoryText,
		SkillsIndex:    catalog.Section(),
		SkillBodies:    bodies,
		ProjectPrompts: projectLayers(proj),
		TeamPrompts:    teamLayers(teamAssets),
		TeamMemory:     teamMemoryText(teamAssets, deps.TeamDir, ws.Root(), deps.Logger),
		SessionPrompt:  sess.PromptAppend,
		MaxRounds:      deps.MaxRounds,
		WriteApproval:  deps.WriteApproval,
		Mode:           string(sess.Mode),
		User:           sess.Owner,
		ContextBudget:  deps.ContextBudget,
		TokenRatio:     initialRatio,
		OnTokenRatio: func(r float64) {
			a.saveTokenRatio(ratioKey, r, deps.Logger)
		},
		Compact:   deps.ContextCompact,
		Logger:    deps.Logger,
		Ruleset:   deps.Ruleset,
		OutputDir: deps.OutputDir,
	})
	if err != nil {
		return nil, "", "", err
	}
	system, err := ag.SystemPrompt()
	if err != nil {
		return nil, "", "", err
	}
	// digest 纳入规则集与后端：这一轮由哪套规则、哪个后端跑出来的，必须能事后回答。
	rulesetHash, backendName := "", ""
	if deps.Ruleset != nil {
		rulesetHash = deps.Ruleset.Hash
	}
	if deps.Backend != nil {
		backendName = deps.Backend.Name()
	}
	sum := sha256.Sum256([]byte(registry.Digest() + "|" + rulesetHash + "|" + backendName + "|" + system.Hash))
	return ag, system.Hash, hex.EncodeToString(sum[:]), nil
}

// tokenRatioKey 把估算系数按 `provider/model` 分键。
//
// 为什么不是按 provider：同一供应商下不同模型的分词器差异可能比跨供应商
// 还大；为什么带 model：换模型后旧系数没有参考价值。缺项用 "-" 占位，
// 保证键总是非空（store 拒空键）。
func tokenRatioKey(sessProvider, defaultProvider, model string) string {
	name := strings.TrimSpace(sessProvider)
	if name == "" {
		name = strings.TrimSpace(defaultProvider)
	}
	if name == "" {
		name = "-"
	}
	model = strings.TrimSpace(model)
	if model == "" {
		model = "-"
	}
	return name + "/" + model
}

// TokenRatio 读取某个 `provider/model` 的历史估算系数；0 表示还没有记录。
//
// 暴露成 app 方法主要是给测试与诊断用：生产路径由 newAgent 直接读。
func (a *App) TokenRatio(ctx context.Context, key string) (float64, error) {
	return a.store.TokenRatio(ctx, key)
}

// saveTokenRatio 回写估算系数。失败只记日志：预算精度差一点不该让任务失败。
func (a *App) saveTokenRatio(key string, ratio float64, log *slog.Logger) {
	if a.store == nil {
		return
	}
	if err := a.store.SaveTokenRatio(context.Background(), key, ratio); err != nil {
		if log != nil {
			log.Warn("保存上下文估算系数失败", "key", key, "error", err)
		}
		return
	}
	if log != nil {
		log.Debug("上下文估算系数已保存", "key", key, "ratio", ratio)
	}
}

// resolveSkillBodies 把用户点名的技能解析成提示层正文。
//
// 名字不存在时报错而不是跳过：用户显式点了技能却没加载，等于静默改需求。
func resolveSkillBodies(catalog *skills.Catalog, requested []string) ([]agent.SkillBody, error) {
	if len(requested) == 0 {
		return nil, nil
	}
	if catalog == nil || catalog.Len() == 0 {
		return nil, fmt.Errorf("app: 没有可用的技能（检查 agent.skills 与 skills_dirs）")
	}
	seen := make(map[string]bool, len(requested))
	out := make([]agent.SkillBody, 0, len(requested))
	for _, name := range requested {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		text, err := catalog.Body(name)
		if err != nil {
			return nil, fmt.Errorf("app: 加载技能 %q: %w", name, err)
		}
		out = append(out, agent.SkillBody{Name: name, Text: text})
	}
	return out, nil
}

// startLocked 启动执行协程。调用方必须持有 runtimeMu。
func (a *App) startLocked(sess domain.Session, task domain.Task, ag *agent.Agent, deps *RuntimeDeps) {
	// 一个会话同时只能有一个 run。走到这里说明调用方的判定已经过时（例如
	// 两个协程同时把会话看成空闲）：此时绝不能覆盖旧 run——旧 run 的 cancel
	// 与 done 会就此失联，两个任务也会同时写同一份上下文。
	if cur := a.runs[sess.ID]; cur != nil {
		deps.Logger.Error("会话已有运行中的任务，新的任务放回队首",
			"session", sess.ID, "running", cur.taskID, "task", task.ID)
		a.queue[sess.ID] = append([]pendingTask{{
			sess: sess, task: task, ag: ag, deps: deps,
		}}, a.queue[sess.ID]...)
		return
	}

	// 全局并发槽：拿不到就把任务放回队首，等 clearRun 里的 pump 来补位。
	// 不能在这里阻塞等待——调用方持有 runtimeMu，阻塞会卡住所有会话。
	if !a.tryAcquireSlot() {
		deps.Logger.Warn("并发槽已满，任务放回队首",
			"session", sess.ID, "task", task.ID)
		a.queue[sess.ID] = append([]pendingTask{{
			sess: sess, task: task, ag: ag, deps: deps,
		}}, a.queue[sess.ID]...)
		return
	}

	// 跨进程占位：同一份数据库可能被多个运行时同时使用。抢不到说明别的
	// 进程已经在跑这个会话（或全局并发已满），把任务放回队首等下一轮。
	if !a.claimTask(a.baseCtx, task) {
		a.releaseSlot()
		a.queue[sess.ID] = append([]pendingTask{{
			sess: sess, task: task, ag: ag, deps: deps,
		}}, a.queue[sess.ID]...)
		return
	}

	ctx, cancel := context.WithCancel(a.baseCtx)
	run := &taskRun{taskID: task.ID, cancel: cancel, done: make(chan struct{})}
	a.runs[sess.ID] = run

	go func() {
		// 顺序按 LIFO：recover 最先跑（先补终态），再让出会话（clearRun），
		// 最后才关闭 done 并释放 ctx。反过来的话，下一个任务可能在失败收尾
		// 落库之前就开跑。
		defer close(run.done)
		defer cancel()
		defer a.clearRun(sess.ID, task.ID)
		// 续租：进程活着但执行很久（含等审批）时，不能让别的运行时把任务
		// 当成失联接管。执行结束（含 panic）由 defer 停掉。
		if a.owner != "" {
			stopRenew := make(chan struct{})
			defer close(stopRenew)
			go a.renewLoop(stopRenew)
		}
		// 槽必须在 clearRun 的 pump 之前释放（defer 是 LIFO）：补位时要看得见空位。
		defer a.releaseSlot()
		started := false
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			// 堆栈只进服务端日志：事件是会话历史，不该被实现细节污染。
			deps.Logger.Error("任务 panic", "task", task.ID, "panic", r, "stack", string(debug.Stack()))

			// 写库不能跟随已取消的 ctx，否则「取消导致 panic」会连终态都写不下。
			canceled := ctx.Err() != nil
			ctx := context.WithoutCancel(ctx)
			if !started {
				// 还没 markRunning：queued 只能迁到 canceled，不能记成 failed。
				if err := a.cancelGhost(ctx, task, "任务启动阶段发生内部错误"); err != nil {
					deps.Logger.Error("补写启动失败终态失败", "task", task.ID, "err", err)
				}
				return
			}
			// panic 会绕过 agent 的工具收尾，先补齐该任务范围内的半成品，
			// 否则回放会留下没有 tool.result 的 tool_use，下一次请求被供应商拒绝。
			a.settlePanickedTask(ctx, task)
			message := fmt.Sprintf("任务内部错误：%v", r)
			if canceled {
				message = fmt.Sprintf("任务取消时发生内部错误：%v", r)
			}
			a.finishAfterPanic(ctx, task, canceled, message)
		}()

		// 取消可能发生在协程启动之前：markRunning 用不随 ctx 取消的 context
		// 写库，否则任务会停在 running 而没有任何终态。
		if err := a.markRunning(context.WithoutCancel(ctx), task); err != nil {
			var te *domain.TransitionError
			if errors.As(err, &te) && te.From == domain.TaskQueued {
				// 排队期间被取消：没有可以推进的东西，直接让出会话。
				// 只有 from=queued 才算这种情况；from=running 说明同一个任务被
				// 启动了两次，那是编程错误，必须留痕。
				return
			}
			deps.Logger.Error("标记任务运行失败", "task", task.ID, "err", err)
			// 已经进了数据库的 queued 任务必须有个终态，否则它会永远挂在
			// 会话里，客户端也看不出它已经死了。
			if ferr := a.failTask(context.WithoutCancel(ctx), task,
				fmt.Sprintf("标记任务运行失败：%v", err)); ferr != nil {
				deps.Logger.Error("补写任务终态失败", "task", task.ID, "err", ferr)
			}
			return
		}
		started = true
		if err := ag.Run(ctx, task); err != nil {
			deps.Logger.Error("任务执行失败", "task", task.ID, "err", err)
		}
	}()
}

// failTask 为还没交给 agent 的任务补一条失败终态。
//
// 只覆盖「协程没能走到 agent.Run」这一小段：agent 接管之后的终态由它自己写。
func (a *App) failTask(ctx context.Context, task domain.Task, message string) error {
	from := task.Status
	if from == "" {
		from = domain.TaskQueued
	}
	ev, err := domain.NewEvent(domain.EventTaskStatus, task.SessionID, task.ID, domain.TaskStatusPayload{
		From:   from,
		To:     domain.TaskFailed,
		Reason: "internal_error",
		Error:  message,
	})
	if err != nil {
		return err
	}
	return a.commit(func() ([]domain.Event, error) {
		return a.store.Apply(ctx, domain.Transition{
			TaskID: task.ID,
			To:     domain.TaskFailed,
			Reason: message,
			Events: []domain.Event{ev},
		})
	})
}

// panic 补写用到的说明。工具调用与审批是「半成品」，值得写明原因；对外
// 事件里只有一句人话，堆栈永远不落库。
const (
	panicNote        = "任务内部错误，工具调用未完成"
	panicUnknownNote = "任务内部错误，结果未知"
)

// settlePanickedTask 收尾 panic 任务范围内的半成品：待审批、工具调用、提案。
//
// panic 会绕过 agent 的 abortTool/审批收尾，若不补齐，事件日志里会留下
// 「有 tool_use、无 tool.result」的历史，下一次请求会被供应商直接拒绝。
// 这里逐条提交并只记日志，不因单条失败中断整体收尾。
func (a *App) settlePanickedTask(ctx context.Context, task domain.Task) {
	logger := a.logger()

	pending, err := a.store.PendingApprovals(ctx)
	if err != nil {
		logger.Error("读取待审批失败，跳过审批收尾", "task", task.ID, "err", err)
	} else {
		for _, approval := range pending {
			if approval.TaskID != task.ID {
				continue
			}
			// 读与写之间有窗口：用户可能刚好批准了这条审批。重读一次，
			// 已裁决就让给 ResolveApproval，不能把决定覆盖成 expired。
			fresh, aerr := a.store.GetApproval(ctx, approval.ID)
			if aerr != nil {
				logger.Error("重读审批失败，跳过该条", "task", task.ID, "approval", approval.ID, "err", aerr)
				continue
			}
			if fresh.Decision != "" {
				continue
			}
			approval = fresh
			approval.Decision = domain.DecisionExpired
			approval.Source = domain.SourceSystem
			approval.ResolvedAt = domain.Now()
			approval.Note = panicNote
			ev, err := domain.NewEvent(domain.EventApprovalResolved, task.SessionID, task.ID,
				domain.ApprovalResolvedPayload{
					ApprovalID: approval.ID,
					Decision:   domain.DecisionExpired,
					Source:     domain.SourceSystem,
					Note:       approval.Note,
				})
			if err != nil {
				logger.Error("构造审批失效事件失败", "task", task.ID, "approval", approval.ID, "err", err)
				continue
			}
			tr := domain.Transition{TaskID: task.ID, Approval: &approval, Events: []domain.Event{ev}}
			call, err := a.store.GetToolCall(ctx, approval.ToolCallID)
			switch {
			case err == nil && call.Status == domain.ToolWaitingApprove:
				call.Status = domain.ToolCanceled
				call.EndedAt = domain.Now()
				call.Error = panicNote
				tr.ToolCall = &call
				resultEv, rerr := domain.NewEvent(domain.EventToolResult, task.SessionID, task.ID,
					domain.ToolResultPayload{
						Tool:       call.Name,
						ToolCallID: string(call.ID),
						Status:     string(domain.ToolCanceled),
						IsError:    true,
						Output:     panicNote + "，工具未执行",
					})
				if rerr != nil {
					logger.Error("构造工具结果事件失败", "task", task.ID, "tool_call", call.ID, "err", rerr)
					continue
				}
				tr.Events = append(tr.Events, resultEv)
			case err == nil, errors.Is(err, domain.ErrNotFound):
			default:
				logger.Error("读取工具调用失败", "task", task.ID, "tool_call", approval.ToolCallID, "err", err)
			}
			if err := a.commit(func() ([]domain.Event, error) { return a.store.Apply(ctx, tr) }); err != nil {
				logger.Error("收尾待审批失败", "task", task.ID, "approval", approval.ID, "err", err)
				continue
			}
			if err := a.expireProposalOfWithNote(ctx, task, approval.ToolCallID, panicNote); err != nil {
				logger.Error("收尾提案失败", "task", task.ID, "tool_call", approval.ToolCallID, "err", err)
			}
		}
	}

	calls, err := a.store.UnfinishedToolCalls(ctx)
	if err != nil {
		logger.Error("读取未完成工具调用失败", "task", task.ID, "err", err)
		return
	}
	for _, call := range calls {
		if call.TaskID != task.ID {
			continue
		}
		decided, err := a.approvalDecided(ctx, call)
		if err != nil {
			logger.Error("判断审批状态失败", "task", task.ID, "tool_call", call.ID, "err", err)
		}
		note := panicNote
		if decided {
			note = panicUnknownNote
		}
		call.Status = domain.ToolCanceled
		call.EndedAt = domain.Now()
		call.Error = note
		ev, err := domain.NewEvent(domain.EventToolResult, call.SessionID, call.TaskID,
			domain.ToolResultPayload{
				Tool:       call.Name,
				ToolCallID: string(call.ID),
				Status:     string(domain.ToolCanceled),
				IsError:    true,
				Output:     note + "，未产生结果",
			})
		if err != nil {
			logger.Error("构造工具结果事件失败", "task", task.ID, "tool_call", call.ID, "err", err)
			continue
		}
		if err := a.commit(func() ([]domain.Event, error) {
			return a.store.Apply(ctx, domain.Transition{
				TaskID:   call.TaskID,
				ToolCall: &call,
				Events:   []domain.Event{ev},
			})
		}); err != nil {
			logger.Error("收尾未完成工具调用失败", "task", task.ID, "tool_call", call.ID, "err", err)
		}
		if err := a.expireProposalOfWithNote(ctx, task, call.ID, note); err != nil {
			logger.Error("收尾提案失败", "task", task.ID, "tool_call", call.ID, "err", err)
		}
	}
}

// finishAfterPanic 按任务的**当前**状态补写 panic 终态。
//
// 不能沿用提交时的 task.Status（那是 queued）：事件里的 from 必须反映库里
// 真实状态。已有终态时只告警不覆盖——收尾阶段的 panic 不该抹掉正常结局。
func (a *App) finishAfterPanic(ctx context.Context, task domain.Task, canceled bool, message string) {
	logger := a.logger()
	current, err := a.store.GetTask(ctx, task.ID)
	if err != nil {
		logger.Error("读取任务失败，无法补写 panic 终态", "task", task.ID, "err", err)
		return
	}
	if current.Status.Terminal() {
		logger.Warn("任务已有终态，跳过 panic 补写", "task", task.ID, "status", current.Status)
		return
	}

	to, reason := domain.TaskFailed, "internal_error"
	if canceled {
		to, reason = domain.TaskCanceled, "canceled"
	}
	ev, err := domain.NewEvent(domain.EventTaskStatus, current.SessionID, current.ID,
		domain.TaskStatusPayload{
			From:   current.Status,
			To:     to,
			Reason: reason,
			Error:  message,
		})
	if err != nil {
		logger.Error("构造 panic 终态事件失败", "task", task.ID, "err", err)
		return
	}
	tr := domain.Transition{TaskID: current.ID, To: to, Events: []domain.Event{ev}}
	if to == domain.TaskFailed {
		tr.Reason = message
	}
	err = a.commit(func() ([]domain.Event, error) { return a.store.Apply(ctx, tr) })
	var te *domain.TransitionError
	switch {
	case errors.As(err, &te):
		logger.Warn("panic 终态补写与并发迁移冲突", "task", task.ID, "err", err)
	case err != nil:
		logger.Error("补写 panic 终态失败", "task", task.ID, "err", err)
	}
}

// tryAcquireSlot 尝试占一个跨会话并发槽；没有配置上限时永远成功。
func (a *App) tryAcquireSlot() bool {
	if a.slots == nil {
		return true
	}
	select {
	case a.slots <- struct{}{}:
		return true
	default:
		return false
	}
}

// releaseSlot 归还一个并发槽。重复归还不会让计数变负。
func (a *App) releaseSlot() {
	if a.slots == nil {
		return
	}
	select {
	case <-a.slots:
	default:
	}
}

func (a *App) slotsFull() bool {
	return a.slots != nil && len(a.slots) >= cap(a.slots)
}

// pumpLocked 遍历所有排队会话，给空出来的并发槽补位。
// 调用方必须持有 runtimeMu；槽满或已关闭时直接返回。
func (a *App) pumpLocked() {
	if a.closed {
		return
	}
	for sid, list := range a.queue {
		if len(list) == 0 || a.slotsFull() {
			continue
		}
		a.startNextLocked(sid)
	}
}

func (a *App) clearRun(sessionID domain.SessionID, taskID domain.TaskID) {
	a.runtimeMu.Lock()
	defer a.runtimeMu.Unlock()
	if run, ok := a.runs[sessionID]; ok && run.taskID == taskID {
		delete(a.runs, sessionID)
		// 会话让出来了：队首如果还有任务，立刻接班。启动仍在同一把锁内，
		// 否则两个协程都可能看到「没有 run」。
		if !a.closed {
			a.startNextLocked(sessionID)
			// 本会话让出的同时，别的会话可能也在等槽位：统一补位。
			a.pumpLocked()
		}
	}
}

// markRunning 记录 queued → running，并发布 round 之外的第一条状态事件。
func (a *App) markRunning(ctx context.Context, task domain.Task) error {
	ev, err := domain.NewEvent(domain.EventTaskStatus, task.SessionID, task.ID, domain.TaskStatusPayload{
		From: domain.TaskQueued,
		To:   domain.TaskRunning,
	})
	if err != nil {
		return err
	}
	return a.commit(func() ([]domain.Event, error) {
		return a.store.Apply(ctx, domain.Transition{
			TaskID: task.ID,
			To:     domain.TaskRunning,
			Events: []domain.Event{ev},
		})
	})
}

// CancelTask 取消排队中或运行中的任务。已终止的任务是幂等的空操作。
func (a *App) CancelTask(ctx context.Context, sessionID domain.SessionID, taskID domain.TaskID) error {
	a.runtimeMu.Lock()
	// 关闭已经在进行：没有可取消的东西了，也不应该再往后写库（store 紧随
	// 着就要关）。与 Close 置位 closed 共用这把锁，所以判定是准确的。
	if a.closed {
		a.runtimeMu.Unlock()
		return ErrAppClosed
	}
	run := a.runs[sessionID]
	if run != nil && run.taskID == taskID {
		a.runtimeMu.Unlock()
		// 运行中的任务由 agent 观察 ctx 自行收尾并记录 canceled。
		run.cancel()
		return nil
	}
	// 排队中的任务先出队：否则它会在下一次 clearRun 时被当作队首拉起，
	// 白跑一个协程才撞上「已取消」的非法迁移。
	a.removeQueuedLocked(sessionID, taskID)
	a.runtimeMu.Unlock()

	// 之后的读写都不跟随调用方 ctx：客户端常在发完 task.cancel 后立刻断开，
	// 沿用连接 ctx 会让「取消」随连接一起失效，排队中的任务永远停在 queued。
	ctx = context.WithoutCancel(ctx)

	task, err := a.store.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if task.Status.Terminal() {
		return nil
	}

	// 没有本地协程的 running 任务来自上一次进程（v1 不自动续跑）：
	// 直接标 canceled，避免它永远占着会话。
	ev, err := domain.NewEvent(domain.EventTaskStatus, task.SessionID, task.ID, domain.TaskStatusPayload{
		From:   task.Status,
		To:     domain.TaskCanceled,
		Reason: "canceled",
	})
	if err != nil {
		return err
	}
	return a.commit(func() ([]domain.Event, error) {
		return a.store.Apply(ctx, domain.Transition{
			TaskID: taskID,
			To:     domain.TaskCanceled,
			Events: []domain.Event{ev},
		})
	})
}

// Record 实现 agent.Recorder：一次原子迁移（落库 + 广播）。
func (a *App) Record(ctx context.Context, tr domain.Transition) error {
	return a.commit(func() ([]domain.Event, error) {
		return a.store.Apply(ctx, tr)
	})
}

// Events 实现 agent.Recorder：读取会话历史用于重建上下文。
//
// 超过 maxEvents 时保留**最新**的一段。历史是向前读的，丢最新会把用户本次
// 提问（task.queued）一起丢掉，模型就看不到要回答什么了。
func (a *App) Events(ctx context.Context, sessionID domain.SessionID) ([]domain.Event, error) {
	const (
		batch     = 500
		maxEvents = 20000
	)
	var out []domain.Event
	var from domain.Seq
	for {
		chunk, err := a.store.Replay(ctx, sessionID, from, batch)
		if err != nil {
			return nil, err
		}
		out = append(out, chunk...)
		if len(chunk) < batch {
			break
		}
		// 一边读一边裁，避免长会话把整段历史都留在内存里。
		if len(out) > 2*maxEvents {
			out = tailEvents(out, maxEvents)
		}
		from = chunk[len(chunk)-1].Seq
	}
	return tailEvents(out, maxEvents), nil
}

// tailEvents 保留最后 max 条事件，并把起点对齐到 task.queued。
//
// 对齐是必需的：一条孤立的 assistant.message（它的提问已被丢掉）会让重建出
// 的消息序列以助手开头，供应商会直接拒绝这种历史。
func tailEvents(events []domain.Event, max int) []domain.Event {
	if max <= 0 || len(events) <= max {
		return events
	}
	start := len(events) - max
	for start < len(events) && events[start].Type != domain.EventTaskQueued {
		start++
	}
	if start >= len(events) {
		// 窗口里没有提问边界（单任务事件就超过上限）：只能硬切，历史可能以
		// assistant.message/tool.result 开头；仅极端会话会走到这里。
		start = len(events) - max
	}
	return events[start:]
}

// Delta 实现 agent.Recorder：临时帧只扇出、不落库，Seq 保持 0。
func (a *App) Delta(ctx context.Context, ev domain.Event) error {
	if ev.Seq != 0 {
		return fmt.Errorf("app: 增量帧不应带 seq（收到 %d）", ev.Seq)
	}
	a.hub.Publish([]domain.Event{ev})
	return nil
}

// leftoverRun 是关闭窗口用完仍然活着的任务。
type leftoverRun struct {
	taskID domain.TaskID
	done   chan struct{}
}

// waitRuns 等待所有运行中的任务收尾，返回窗口用完仍未结束的那些任务。
func (a *App) waitRuns(timeout time.Duration) []leftoverRun {
	a.runtimeMu.Lock()
	runs := make([]leftoverRun, 0, len(a.runs))
	for _, run := range a.runs {
		runs = append(runs, leftoverRun{taskID: run.taskID, done: run.done})
	}
	a.runtimeMu.Unlock()

	deadline := time.After(timeout)
	for i, run := range runs {
		select {
		case <-run.done:
		case <-deadline:
			// 一旦超时，剩下的任务同样等不到了：全部交回调用方处置。
			return runs[i:]
		}
	}
	return nil
}

// errAbandonSettled 表示任务在补写之前已经自己写了终态。
var errAbandonSettled = errors.New("app: 任务已有终态")

// abandonRuns 为没能在窗口内收尾的任务补写 canceled 终态。
//
// 这些任务的协程还在（baseCancel 已经发出，通常马上就会退出），但 store 紧接
// 着要关：等它们自己写终态就晚了，库会永远停在 running。
//
// 「读当前状态 + 迁移」整段放在 commit 里，靠 commitMu 与协程的写入互斥：读到的
// From 必然与真正迁移时的状态一致，也不会出现「补写先落库、协程随后写 completed
// 失败」的抢跑。窗口边界上刚好收尾的任务靠 done 提前排除。
func (a *App) abandonRuns(left []leftoverRun) {
	logger := a.logger()
	for _, run := range left {
		// 超时判定到这里之间可能已经收尾：done 已关说明终态由协程自己写了。
		select {
		case <-run.done:
			continue
		default:
		}

		err := a.commit(func() ([]domain.Event, error) {
			ctx := context.Background()
			task, err := a.store.GetTask(ctx, run.taskID)
			if err != nil {
				return nil, err
			}
			if task.Status.Terminal() {
				return nil, errAbandonSettled
			}
			ev, err := domain.NewEvent(domain.EventTaskStatus, task.SessionID, task.ID, domain.TaskStatusPayload{
				From:   task.Status,
				To:     domain.TaskCanceled,
				Reason: "shutdown",
			})
			if err != nil {
				return nil, err
			}
			return a.store.Apply(ctx, domain.Transition{
				TaskID: task.ID,
				To:     domain.TaskCanceled,
				Reason: "shutdown",
				Events: []domain.Event{ev},
			})
		})

		var te *domain.TransitionError
		switch {
		case err == nil:
			logger.Warn("任务未在关闭窗口内收尾，已补写 canceled", "task", run.taskID)
		case errors.Is(err, errAbandonSettled), errors.As(err, &te):
			// 协程在窗口边界上刚好收尾：库里已是终态，不必也不该再写一条。
		default:
			logger.Error("关闭时补写任务终态失败", "task", run.taskID, "err", err)
		}
	}
}

// logger 返回运行依赖里的 logger；未配置执行时退回默认 logger。
func (a *App) logger() *slog.Logger {
	if deps := a.currentRuntime(); deps != nil && deps.Logger != nil {
		return deps.Logger
	}
	return slog.Default()
}
