// Package boot 负责把一个配置目录变成可用的运行时：数据库、事件、规则、
// 执行后端、工具来源与会话服务。
//
// 它同时被 `jiaoag serve`（监听端口给 Web/远程用）和 `jiaoag`（TUI 内嵌运行
// 时，直接持有同一个 Stack，不经过网络）使用。两者共用同一套装配顺序，避免
// 「直连能跑、起服务就不行」这类只在一条路径上复现的问题。
package boot

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kennethfan/jiaoag/internal/app"
	"github.com/kennethfan/jiaoag/internal/config"
	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/event"
	execpkg "github.com/kennethfan/jiaoag/internal/exec"
	impkg "github.com/kennethfan/jiaoag/internal/im"
	"github.com/kennethfan/jiaoag/internal/llm"
	mcppkg "github.com/kennethfan/jiaoag/internal/mcp"
	notifypkg "github.com/kennethfan/jiaoag/internal/notify"
	"github.com/kennethfan/jiaoag/internal/perm"
	pluginpkg "github.com/kennethfan/jiaoag/internal/plugin"
	"github.com/kennethfan/jiaoag/internal/protocol"
	"github.com/kennethfan/jiaoag/internal/rpc"
	serverpkg "github.com/kennethfan/jiaoag/internal/server"
	"github.com/kennethfan/jiaoag/internal/skills"
	"github.com/kennethfan/jiaoag/internal/store"
	"github.com/kennethfan/jiaoag/internal/team"
	ticketpkg "github.com/kennethfan/jiaoag/internal/ticket"
	"github.com/kennethfan/jiaoag/internal/tools"
	"github.com/kennethfan/jiaoag/internal/version"
	"github.com/kennethfan/jiaoag/internal/workspace"
)

// Options 描述一次启动。
type Options struct {
	// CfgPath 为空时使用默认路径。
	CfgPath string
	// Listen 非空时覆盖配置里的 server.listen（只有 serve 需要）。
	Listen string
	Log    *slog.Logger
	// Kind 是运行时类型（serve / tui），只用于观测，不影响调度。
	Kind string
}

// Stack 是一次启动的全部资源。Close 幂等，按依赖逆序收尾。
type Stack struct {
	Cfg     *config.Config
	App     *app.App
	Core    *rpc.Core
	Streams *rpc.Streams
	Procs   *execpkg.ProcTable
	// ApprovalSecret 是审批票据的 HMAC 密钥：配置优先，否则是数据目录里
	// 自动生成并复用的 approval.secret（多运行时共用一份）。
	ApprovalSecret []byte

	db        *store.Store
	runtimeID string
	stopBeat  chan struct{}
	stopProcs context.CancelFunc
	// stopRetention 停止自动清理循环（storage.retention_days > 0 时才启动）。
	stopRetention chan struct{}
	notify        *notifypkg.Dispatcher
	im            []impkg.Channel
	log           *slog.Logger
	mcp           *mcppkg.Manager
	plugin        *pluginpkg.Manager
	closed        bool
}

// RuntimeID 是本进程的运行时标识，写进任务占位与 runtimes 表。
func (s *Stack) RuntimeID() string { return s.runtimeID }

// DB 暴露存储句柄，供测试与只读用途核对运行时/占位状态。
func (s *Stack) DB() *store.Store { return s.db }

// Close 关闭运行时。顺序与启动相反：旁路能力先关，最后才是数据库。
func (s *Stack) Close() {
	if s == nil || s.closed {
		return
	}
	s.closed = true
	if s.stopProcs != nil {
		s.stopProcs()
	}
	if s.stopRetention != nil {
		close(s.stopRetention)
	}
	for _, ch := range s.im {
		ch.Close()
	}
	if s.notify != nil {
		s.notify.Close()
	}
	if s.plugin != nil {
		s.plugin.Close()
	}
	if s.mcp != nil {
		s.mcp.Close()
	}
	if s.stopBeat != nil {
		close(s.stopBeat)
	}
	if s.db != nil && s.runtimeID != "" {
		// 正常退出：立刻注销，别让别的运行时等到心跳超时。
		// 必须早于 App.Close：App.Close 会关掉数据库。
		_ = s.db.RemoveRuntime(context.Background(), s.runtimeID)
	}
	if s.App != nil {
		s.App.Close()
	}
}

// observeIM 把审批事件推成一张飞书卡片。
//
// 这里是旁路：必须立刻返回。投递失败只记日志——审批本身仍在库里等着，
// TUI、网页、webhook 都能看到它。
func (s *Stack) observeIM(ev domain.Event, link func(approvalID, sessionID string) (url, path string)) {
	if len(s.im) == 0 || ev.Type != domain.EventApprovalRequested {
		return
	}
	var p domain.ApprovalRequestedPayload
	if err := json.Unmarshal(ev.Payload, &p); err != nil {
		return
	}
	detailURL, detailPath := "", ""
	if link != nil {
		detailURL, detailPath = link(string(p.ApprovalID), string(ev.SessionID))
	}
	card := impkg.CardFor(p, string(ev.SessionID), string(ev.TaskID), detailURL, detailPath)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := impkg.SendAll(ctx, s.im, card); err != nil {
			s.log.Warn("推送飞书审批卡片失败", "approval", card.ApprovalID, "err", err)
		}
	}()
}

// Open 装配运行时。任何一步失败都会把已经拿到的资源收回去。
func Open(ctx context.Context, opts Options) (*Stack, error) {
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}

	cfg, err := config.Load(opts.CfgPath)
	if err != nil {
		return nil, err
	}
	if opts.Listen != "" {
		cfg.Server.Listen = opts.Listen
	}
	if err := cfg.ValidateServer(); err != nil {
		return nil, err
	}

	stack := &Stack{Cfg: cfg, log: log}
	fail := func(err error) (*Stack, error) {
		stack.Close()
		return nil, err
	}

	policyDir, err := config.ExpandHome(cfg.Policy.Dir)
	if err != nil {
		return fail(err)
	}
	feedKeys, err := cfg.FeedKeys()
	if err != nil {
		return fail(err)
	}
	ruleset, err := perm.NewLoader(policyDir).WithFeedKeys(feedKeys).Load()
	if err != nil {
		return fail(err)
	}
	for _, w := range ruleset.Warnings {
		log.Warn("规则加载提示", "detail", w)
	}
	backend, err := newExecBackend(cfg.Exec.Backend)
	if err != nil {
		return fail(err)
	}

	db, err := store.Open(ctx, cfg.Storage.DBPath)
	if err != nil {
		return fail(err)
	}
	stack.db = db
	// 访问令牌以库为准（ADR-0060）：库为空时才把配置里的那份导入，
	// 之后改配置不再影响认证——否则「轮换过的令牌」会在重启后复活。
	if err := seedServerTokens(ctx, db, cfg, log); err != nil {
		return fail(err)
	}
	// 运行时注册与心跳：多进程共用一个数据目录时，靠它判断谁还活着。
	stack.runtimeID = newRuntimeID()
	kind := opts.Kind
	if kind == "" {
		kind = "tui"
	}
	now := time.Now()
	if err := db.RegisterRuntime(ctx, store.Runtime{
		ID: stack.runtimeID, PID: os.Getpid(), Host: hostname(),
		Kind: kind, StartedAt: now, HeartbeatAt: now,
	}); err != nil {
		return fail(err)
	}
	stack.stopBeat = make(chan struct{})
	go heartbeatLoop(db, stack.runtimeID, stack.stopBeat, log)

	application := app.New(db, event.NewHub())
	stack.App = application

	stack.mcp = mcppkg.NewManager(mcppkg.Options{Servers: mcpServers(cfg), Logger: log})
	stack.plugin = pluginpkg.NewManager(pluginpkg.Options{
		Servers: pluginServers(cfg),
		Logger:  log,
		Version: version.Version,
	})
	stack.notify = notifypkg.New(notifyHooks(cfg, log), log)

	secret, err := approvalSecret(cfg)
	if err != nil {
		return fail(err)
	}
	stack.ApprovalSecret = secret
	// 票据总是生成：没有 public_url 时只给相对路径，让知道主机名的一方
	// （IM 机器人、脚本）自己拼出完整地址。没有密钥才完全不生成。
	// webhook 与 IM 卡片共用同一个生成器，两条通道给出的是同一张票据。
	var ticketLink func(approvalID, sessionID string) (url, path string)
	if len(secret) > 0 {
		base := strings.TrimRight(cfg.Server.PublicURL, "/")
		ttl := cfg.Server.ApprovalTicketTTLDuration()
		ticketLink = func(approvalID, sessionID string) (string, string) {
			raw, err := ticketpkg.Issue(secret, ticketpkg.Ticket{
				ApprovalID: approvalID,
				SessionID:  sessionID,
				Expires:    time.Now().Add(ttl),
			})
			if err != nil {
				log.Warn("生成审批票据失败", "approval", approvalID, "err", err)
				return "", ""
			}
			path := "/m/a/" + raw
			if base == "" {
				return "", path
			}
			return base + path, path
		}
	}
	if stack.notify != nil && ticketLink != nil {
		stack.notify.SetLinkBuilder(ticketLink)
	}

	// IM 审批：三条通道各自长连接，都不需要公网。连不上只记日志——IM 是旁路
	// 能力，不该因为它不可用而让服务端起不来（与 webhook 一致）。
	handler := func(channel string) impkg.Handler {
		return func(ctx context.Context, item impkg.Item, decision domain.Decision) error {
			return application.ResolveApproval(ctx,
				domain.SessionID(item.SessionID), domain.ApprovalID(item.ApprovalID),
				decision, "通过"+channel+"审批")
		}
	}
	if cfg.IM.Feishu.IsEnabled() {
		secret, err := cfg.IM.Feishu.AppSecret.Resolve()
		if err != nil {
			return fail(fmt.Errorf("im.feishu.app_secret: %w", err))
		}
		bot, err := impkg.NewFeishu(impkg.FeishuOptions{
			AppID:        cfg.IM.Feishu.AppID,
			AppSecret:    secret,
			ChatID:       cfg.IM.Feishu.ChatID,
			AllowedUsers: cfg.IM.Feishu.AllowedUsers,
			Domain:       cfg.IM.Feishu.Domain,
			Logger:       log,
		})
		if err != nil {
			return fail(err)
		}
		bot.Start(ctx, handler("飞书"))
		stack.im = append(stack.im, bot)
	}
	if cfg.IM.DingTalk.IsEnabled() {
		secret, err := cfg.IM.DingTalk.ClientSecret.Resolve()
		if err != nil {
			return fail(fmt.Errorf("im.dingtalk.client_secret: %w", err))
		}
		bot, err := impkg.NewDingTalk(impkg.DingTalkOptions{
			ClientID:        cfg.IM.DingTalk.ClientID,
			ClientSecret:    secret,
			RobotCode:       cfg.IM.DingTalk.RobotCode,
			ConversationID:  cfg.IM.DingTalk.ConversationID,
			AllowedStaffIDs: cfg.IM.DingTalk.AllowedStaffIDs,
			Logger:          log,
		})
		if err != nil {
			return fail(err)
		}
		bot.Start(ctx, handler("钉钉"))
		stack.im = append(stack.im, bot)
	}
	if cfg.IM.WeCom.IsEnabled() {
		secret, err := cfg.IM.WeCom.Secret.Resolve()
		if err != nil {
			return fail(fmt.Errorf("im.wecom.secret: %w", err))
		}
		bot, err := impkg.NewWeCom(impkg.WeComOptions{
			BotID:        cfg.IM.WeCom.BotID,
			Secret:       secret,
			ChatID:       cfg.IM.WeCom.ChatID,
			UseCard:      cfg.IM.WeCom.UseCard,
			AllowedUsers: cfg.IM.WeCom.AllowedUsers,
			Logger:       log,
		})
		if err != nil {
			return fail(err)
		}
		bot.Start(ctx, handler("企业微信"))
		stack.im = append(stack.im, bot)
	}

	// 后台命令表按单会话上限 4 条（超出由工具层报错，不排队）。
	// 接上共享存储：别的运行时能看到这些进程，并只能投递停止意图。
	stack.Procs = execpkg.NewProcTable(4)
	procCtx, stopProcs := context.WithCancel(context.Background())
	stack.stopProcs = stopProcs
	stack.Procs.Attach(procStore{db: db}, stack.runtimeID, procCtx)
	// 属主已经失联的后台进程只标 orphaned，不代为 kill（pid 可能被复用）。
	if lives, err := db.LiveRuntimes(ctx, time.Now().Add(-30*time.Second)); err == nil {
		ids := make([]string, 0, len(lives))
		for _, rt := range lives {
			ids = append(ids, rt.ID)
		}
		if n, err := db.OrphanBackgroundProcs(ctx, ids); err != nil {
			log.Warn("标记孤儿后台进程失败", "err", err)
		} else if n > 0 {
			log.Warn("发现属主已失联的后台进程，只读展示不再管理", "count", n)
		}
	}
	deps := runtimeDeps(cfg, log, backend, ruleset, stack.mcp, stack.plugin, stack.Procs)
	deps.RuntimeID = stack.runtimeID
	deps.Notify = func(ev domain.Event) {
		if stack.notify != nil {
			stack.notify.Observe(ev)
		}
		stack.observeIM(ev, ticketLink)
	}
	if err := application.ConfigureRuntime(deps); err != nil {
		return fail(err)
	}
	log.Info("数据已就绪", "db", cfg.Storage.DBPath)
	log.Info("执行环境已就绪", "policy", ruleset.Version, "policy_hash", ruleset.Hash[:12],
		"rules", len(ruleset.Rules), "policy_dir", policyDir, "backend", backend.Name())

	stack.Core = rpc.NewCore(application, cfg, log)
	stack.Streams = rpc.NewStreams(application, log)
	// 运行时自述在装配完成时定格：策略、后端、预算都不会在运行中变。
	stack.Core.SetRuntimeInfo(func() protocol.RuntimeInfoPayload {
		return describeRuntime(cfg, kind, stack.runtimeID, ruleset, backend, log)
	})
	if days := cfg.Storage.RetentionDays; days > 0 {
		stack.stopRetention = make(chan struct{})
		go retentionLoop(application, time.Duration(days)*24*time.Hour, stack.stopRetention, log)
	}
	return stack, nil
}

// retentionLoop 按 storage.retention_days 定期删掉过期会话：启动时先跑一次，
// 之后每 24 小时一次。多个运行时同时开会各自跑——删除是幂等的，第二个通常
// 什么也找不到。
func retentionLoop(a *app.App, olderThan time.Duration, stop <-chan struct{}, log *slog.Logger) {
	prune := func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		cands, err := a.PruneCandidates(ctx, olderThan, time.Now())
		if err != nil {
			log.Warn("保留策略：列出过期会话失败", "err", err)
			return
		}
		if len(cands) == 0 {
			return
		}
		ids := make([]string, 0, len(cands))
		for _, c := range cands {
			ids = append(ids, c.ID)
		}
		deleted, err := a.PruneSessions(ctx, ids)
		if err != nil {
			// 某个会话刚好有任务进来就会删不掉，这属于正常情况，不当成故障。
			log.Info("保留策略：部分过期会话未删除", "deleted", deleted, "candidates", len(ids), "err", err)
			return
		}
		log.Info("保留策略：已删除过期会话", "deleted", deleted, "retention_days", int(olderThan.Hours()/24))
	}

	prune()
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			prune()
		}
	}
}

// newRuntimeID 生成运行时标识：主机 + pid + 启动时刻，足以区分同机多进程，
// 也能在看日志时一眼认出是谁。
func newRuntimeID() string {
	return fmt.Sprintf("%s:%d:%d", hostname(), os.Getpid(), time.Now().UnixNano())
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "unknown"
	}
	return h
}

// heartbeatLoop 每 5 秒刷新一次心跳。进程崩溃时心跳停止，30 秒后被视为死亡。
func heartbeatLoop(db *store.Store, id string, stop <-chan struct{}, log *slog.Logger) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			if err := db.HeartbeatRuntime(context.Background(), id, time.Now()); err != nil {
				log.Warn("刷新运行时心跳失败", "err", err)
			}
		}
	}
}

// notifyHooks 把配置翻译成通知端点。secret 解析失败只跳过该端点：
// 通知是旁路能力，不该因为它配错而让服务端起不来（配置校验已先挡过一遍）。
func notifyHooks(cfg *config.Config, log *slog.Logger) []notifypkg.Hook {
	var hooks []notifypkg.Hook
	for _, w := range cfg.Notify.Webhooks {
		if !w.IsEnabled() {
			continue
		}
		secret := ""
		if w.Secret != "" {
			v, err := w.Secret.Resolve()
			if err != nil {
				log.Error("通知 secret 解析失败，跳过该端点", "hook", w.Name, "err", err)
				continue
			}
			secret = v
		}
		events := make(map[notifypkg.Kind]bool, len(w.Events))
		for _, e := range w.Events {
			events[notifypkg.Kind(strings.TrimSpace(e))] = true
		}
		hooks = append(hooks, notifypkg.Hook{
			Name:        w.Name,
			URL:         w.URL,
			Secret:      secret,
			Events:      events,
			MinSeverity: notifypkg.Severity(strings.TrimSpace(w.MinSeverity)),
			Timeout:     time.Duration(w.TimeoutSeconds) * time.Second,
		})
	}
	return hooks
}

// newExecBackend 按配置选执行后端。sandbox 不可用时直接报错：降级必须
// 显式（ADR-0011），不能悄悄回退到 direct。
func newExecBackend(name string) (execpkg.Backend, error) {
	switch name {
	case config.DefaultExecBackend:
		return execpkg.NewDirect(), nil
	case config.SandboxExecBackend:
		b, err := execpkg.NewSandbox()
		if err != nil {
			return nil, fmt.Errorf("exec.backend=sandbox 不可用: %w", err)
		}
		return b, nil
	default:
		return nil, fmt.Errorf("未知执行后端 %q", name)
	}
}

// runtimeDeps 把配置翻译成执行依赖：app 不认识 config，这里做唯一的接线。
func runtimeDeps(cfg *config.Config, log *slog.Logger, backend execpkg.Backend, ruleset *perm.Ruleset, mcpManager *mcppkg.Manager, pluginManager *pluginpkg.Manager, procs *execpkg.ProcTable) app.RuntimeDeps {
	outputDir, err := config.ExpandHome(cfg.Storage.OutputDir)
	if err != nil {
		outputDir = cfg.Storage.OutputDir
	}
	return app.RuntimeDeps{
		Procs:           procs,
		DefaultProvider: defaultProviderName(cfg),
		Provider: func(sess domain.Session) (llm.Provider, string, error) {
			provider, ok := cfg.Provider(sess.Provider)
			if sess.Provider == "" {
				provider, ok = cfg.DefaultProvider()
			}
			if !ok {
				return nil, "", fmt.Errorf("配置里没有供应商 %q", sess.Provider)
			}
			built, err := llm.New(provider)
			if err != nil {
				return nil, "", err
			}
			model := sess.Model
			if model == "" {
				model = provider.Model
			}
			return built, model, nil
		},
		Tools: func(ws *workspace.Workspace, env tools.RuntimeEnv) (*tools.Registry, error) {
			env.EventLimit = cfg.Exec.EventLimit
			env.LogLimit = cfg.Exec.LogLimit
			base := builtinTools(ws, env, cfg)
			// MCP 是增强不是前提：server 起不来时该来源给出空列表，内置工具照常。
			// 项目级 server 与全局同名时覆盖全局（mergeServers 统一处理）。
			sources := []tools.Source{
				tools.NewStaticSource("builtin", base...),
				// MCP 保留在计划模式：LSP 这类只读 server 正是调查代码的主力，
				// 外部调用仍按审批流走（trust: allow 的 server 例外，见文档）。
				mcpManager.Source(ws.Root(), mcppkg.ServersFromProject(env.ProjectServers)),
			}
			if domain.SessionMode(env.Mode) != domain.ModePlan {
				// 插件能提出写入与命令，计划模式下整台来源不装：少一个可被
				// 说服「顺手改一下」的入口。
				sources = append(sources, pluginManager.Source(ws, env))
			}
			registry, errs := tools.NewRegistryFrom(context.Background(), sources...)
			for _, err := range errs {
				log.Warn("工具来源部分不可用", "workspace", ws.Root(), "err", err)
			}
			return registry, nil
		},
		MCPServers: func(root string, extra []mcppkg.Server) []mcppkg.ServerStatus {
			return mcpManager.Status(root, extra)
		},
		Backend:     backend,
		Ruleset:     ruleset,
		OutputDir:   outputDir,
		ExecTimeout: time.Duration(cfg.Exec.TimeoutSeconds) * time.Second,
		Limits: execpkg.Limits{
			CPUSeconds: cfg.Exec.Limits.CPUSeconds,
			MemoryMB:   cfg.Exec.Limits.MemoryMB,
			MaxFiles:   cfg.Exec.Limits.MaxFiles,
		},
		MaxConcurrentTasks: cfg.Agent.MaxConcurrentTasks,
		MaxQueueDepth:      cfg.Agent.MaxQueueDepth,
		MaxRounds:          agentMaxRounds(cfg.Agent.MaxRoundsValue()),
		ContextBudget:      cfg.Agent.ContextBudgetTokenValue(),
		ContextCompact:     cfg.Agent.ContextCompact == config.ContextCompactAuto,
		ResumeQueued:       cfg.Agent.ResumeQueuedEnabled(),
		ApprovalTTL:        cfg.Agent.ApprovalTTLDuration(),
		WriteApproval:      cfg.Agent.WriteApprovalMode(),
		Memory:             cfg.Agent.MemoryEnabled(),
		SkillDirs:          cfg.Agent.SkillDirsFor(),
		TeamDir:            cfg.Team.Dir,
		ProjectMode:        cfg.Project.Mode,
		Logger:             log,
	}
}

// builtinTools 是内置工具集合（不含 MCP 与插件）。
//
// 单独抽出来是为了让 /status 能数清「这台运行时到底给了模型多少工具」，
// 而不必为了报一个数字重新装配一遍注册表。
func builtinTools(ws *workspace.Workspace, env tools.RuntimeEnv, cfg *config.Config) []tools.Tool {
	// 计划模式只装只读能力：写入、命令、后台进程、remember 都不在清单里，
	// 模型连「有这个工具」都看不到，不会许下它做不到的承诺（ADR-0068）。
	plan := domain.SessionMode(env.Mode) == domain.ModePlan
	base := []tools.Tool{
		tools.NewReadFileWithRoots(ws, env.Roots),
		tools.NewGrepWithRoots(ws, env.Roots),
		tools.NewGlobWithRoots(ws, env.Roots),
		tools.NewGitStatus(ws, env), tools.NewGitDiff(ws, env), tools.NewGitLog(ws, env),
	}
	if !plan {
		base = append(base,
			tools.NewWriteFileWithRoots(ws, env.Roots), tools.NewEditFileWithRoots(ws, env.Roots),
			tools.NewRunCommand(ws, env), tools.NewCheckCommand(ws, env),
			tools.NewReadOutput(env), tools.NewStopCommand(env))
	}
	if !plan && cfg.Agent.MemoryEnabled() {
		base = append(base, tools.NewRememberWithTeam(ws, cfg.Team.Dir))
	}
	// 技能索引与工具同源：catalog 由 app 按工作区加载后经 env 传进来。
	if env.Skills != nil {
		base = append(base, tools.NewSkill(env.Skills))
	}
	return base
}

// agentMaxRounds 把配置的轮数翻译成 agent 的约定：0 表示不限制，用 -1 表示。
// defaultProviderName 给「会话没指定供应商」的情况一个名字，用于估算系数
// 分键；名字本身不参与构造，配置里的第一个供应商就是默认供应商。
func defaultProviderName(cfg *config.Config) string {
	if p, ok := cfg.DefaultProvider(); ok {
		return p.Name
	}
	return ""
}

func agentMaxRounds(rounds int) int {
	if rounds == 0 {
		return -1
	}
	return rounds
}

// mcpServers 把配置翻译成 Manager 的启动描述。禁用的条目直接不出现：
// 停用不该是「启动后再关」，那会白起一个进程。
func mcpServers(cfg *config.Config) []mcppkg.Server {
	out := make([]mcppkg.Server, 0, len(cfg.MCP.Servers))
	for _, s := range cfg.MCP.Servers {
		if !s.IsEnabled() {
			continue
		}
		argv := make([]string, 0, 1+len(s.Args))
		argv = append(argv, s.Command)
		argv = append(argv, s.Args...)
		dir := s.Dir
		if dir != "" {
			if expanded, err := config.ExpandHome(dir); err == nil {
				dir = expanded
			}
		}
		env := make([]string, 0, len(s.Env))
		keys := make([]string, 0, len(s.Env))
		for k := range s.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			env = append(env, k+"="+s.Env[k])
		}
		include, exclude := s.ToolFilter()
		out = append(out, mcppkg.Server{
			Name:    s.Name,
			Argv:    argv,
			Env:     env,
			Dir:     dir,
			Timeout: time.Duration(s.TimeoutSeconds) * time.Second,
			Trust:   s.Trust == "allow",
			Include: include,
			Exclude: exclude,
		})
	}
	return out
}

// pluginServers 把配置转成插件管理器的形态。
func pluginServers(cfg *config.Config) []pluginpkg.Server {
	out := make([]pluginpkg.Server, 0, len(cfg.Plugins.Servers))
	for _, s := range cfg.Plugins.Servers {
		if !s.IsEnabled() {
			continue
		}
		argv := make([]string, 0, 1+len(s.Args))
		argv = append(argv, s.Command)
		argv = append(argv, s.Args...)
		dir := s.Dir
		if dir != "" {
			if expanded, err := config.ExpandHome(dir); err == nil {
				dir = expanded
			}
		}
		env := make([]string, 0, len(s.Env))
		keys := make([]string, 0, len(s.Env))
		for k := range s.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			env = append(env, k+"="+s.Env[k])
		}
		out = append(out, pluginpkg.Server{
			Name:    s.Name,
			Argv:    argv,
			Env:     env,
			Dir:     dir,
			Timeout: time.Duration(s.TimeoutSeconds) * time.Second,
		})
	}
	return out
}

// ErrLocked 表示同一数据目录已经有运行时在跑。
var ErrLocked = errors.New("boot: 已经有一个 jiaoag 运行时在使用这个数据目录")

// procStore 把 exec 的后台进程投影写进共享库。放在 boot 里而不是 exec 内部，
// 是为了让 exec 保持「不依赖存储」的定位。
type procStore struct{ db *store.Store }

func (p procStore) RegisterProc(ctx context.Context, rec execpkg.ProcRecord) error {
	return p.db.RegisterBackgroundProc(ctx, store.BackgroundProc{
		ID:         rec.ID,
		SessionID:  rec.SessionID,
		Owner:      rec.Owner,
		PID:        rec.PID,
		OutputPath: rec.OutputPath,
		Argv:       rec.Argv,
		StartedAt:  rec.StartedAt,
		Status:     rec.Status,
	})
}

func (p procStore) MarkProc(ctx context.Context, id, status string) error {
	return p.db.MarkBackgroundProc(ctx, id, status)
}

func (p procStore) ListProcs(ctx context.Context, sessionID string) ([]execpkg.ProcRecord, error) {
	list, err := p.db.ListBackgroundProcs(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	out := make([]execpkg.ProcRecord, 0, len(list))
	for _, rec := range list {
		out = append(out, execpkg.ProcRecord{
			ID:         rec.ID,
			SessionID:  rec.SessionID,
			Owner:      rec.Owner,
			OutputPath: rec.OutputPath,
			PID:        rec.PID,
			Argv:       rec.Argv,
			StartedAt:  rec.StartedAt,
			Status:     rec.Status,
		})
	}
	return out, nil
}

func (p procStore) RequestStop(ctx context.Context, sessionID, id string) error {
	return p.db.RequestBackgroundProcStop(ctx, sessionID, id)
}

func (p procStore) StopRequested(ctx context.Context, id string) (bool, error) {
	return p.db.BackgroundProcStopRequested(ctx, id)
}

func (p procStore) DeleteProc(ctx context.Context, id string) error {
	return p.db.DeleteBackgroundProc(ctx, id)
}

// seedServerTokens 在库还是空的时候把配置里的 token / tokens 导入库。
//
// 只播种一次：之后令牌的真相在 server_tokens 表。这样 `admin token rotate`
// 改的是库，重启也不会被配置文件里的旧值覆盖回来。
func seedServerTokens(ctx context.Context, db *store.Store, cfg *config.Config, log *slog.Logger) error {
	existing, err := db.ServerTokens(ctx)
	if err != nil {
		return err
	}
	if len(existing) > 0 {
		return nil
	}
	src := cfg.Server.AllTokens()
	if len(src) == 0 {
		return errors.New("没有可用的访问令牌：在 server.token(s) 里配一个，或运行 jiaoag admin token create")
	}
	names := make([]string, 0, len(src))
	for _, t := range src {
		value, err := t.Value.Resolve()
		if err != nil {
			return fmt.Errorf("令牌 %q: %w", t.Name, err)
		}
		if err := db.CreateServerTokenWithIdentity(ctx, t.Name, serverpkg.HashToken(value),
			t.EffectiveReadOnly(), strings.TrimSpace(t.User), t.EffectiveRole()); err != nil {
			return err
		}
		names = append(names, t.Name)
	}
	log.Info("已把配置里的访问令牌导入数据库（之后以库为准）", "count", len(names), "names", strings.Join(names, ","))
	return nil
}

// approvalSecret 返回审批票据的 HMAC 密钥。
//
// 优先级：配置里的 server.approval_secret → 数据目录里已有的 approval.secret
// → 新生成一份（0600）写到数据目录。放在数据目录而不是配置里，是为了让
// 同一份数据上的多个运行时自然共用同一把密钥（票据不入库，验签靠它）。
func approvalSecret(cfg *config.Config) ([]byte, error) {
	if cfg.Server.ApprovalSecret != "" {
		value, err := cfg.Server.ApprovalSecret.Resolve()
		if err != nil {
			return nil, fmt.Errorf("解析 server.approval_secret 失败: %w", err)
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return nil, errors.New("server.approval_secret 解析后为空")
		}
		return []byte(value), nil
	}

	path := filepath.Join(filepath.Dir(cfg.Storage.DBPath), "approval.secret")
	if data, err := os.ReadFile(path); err == nil {
		if value := strings.TrimSpace(string(data)); value != "" {
			return []byte(value), nil
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("读取 %s 失败: %w", path, err)
	}

	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, fmt.Errorf("生成审批密钥失败: %w", err)
	}
	value := base64.RawURLEncoding.EncodeToString(buf)
	if err := os.WriteFile(path, []byte(value+"\n"), 0o600); err != nil {
		return nil, fmt.Errorf("写入 %s 失败: %w", path, err)
	}
	return []byte(value), nil
}

// providerPrices 把配置里的单价译成协议结构。只带配了价的供应商：没配价的
// 项让界面显示「未配置」而不是 $0.00——后者会被当成免费。
func providerPrices(cfg *config.Config) []protocol.ProviderPrice {
	out := make([]protocol.ProviderPrice, 0, len(cfg.Providers))
	for _, p := range cfg.Providers {
		if !p.Pricing.Configured() {
			continue
		}
		out = append(out, protocol.ProviderPrice{
			Name:          p.Name,
			InputPerMTok:  p.Pricing.InputPerMTok,
			OutputPerMTok: p.Pricing.OutputPerMTok,
		})
	}
	return out
}

// describeRuntime 汇总这台运行时的行为边界，供 TUI 的 /status 展示。
//
// 这里刻意只做只读的静态描述：策略版本与后端在装配时定死，工具数量按当前
// 工作区算一次——与真正发给模型的工具集合同源（builtinTools），不会因为
// 报数而多起一个 MCP 进程。
func describeRuntime(cfg *config.Config, kind, runtimeID string, ruleset *perm.Ruleset,
	backend execpkg.Backend, log *slog.Logger) protocol.RuntimeInfoPayload {
	wd, err := os.Getwd()
	if err != nil {
		wd = ""
	}
	info := protocol.RuntimeInfoPayload{
		Kind:                kind,
		RuntimeID:           runtimeID,
		Workspace:           wd,
		ServerVersion:       version.Version,
		PolicyVersion:       ruleset.Version,
		PolicyHash:          ruleset.Hash,
		PolicyRules:         len(ruleset.Rules),
		Backend:             backend.Name(),
		WriteApproval:       cfg.Agent.WriteApprovalMode(),
		ProjectMode:         cfg.Project.Mode,
		MaxRounds:           cfg.Agent.MaxRoundsValue(),
		MaxConcurrentTasks:  cfg.Agent.MaxConcurrentTasks,
		ContextBudgetTokens: cfg.Agent.ContextBudgetTokenValue(),
		ApprovalTTL:         cfg.Agent.ApprovalTTL,
		Providers:           providerPrices(cfg),
		DefaultProvider:     defaultProviderName(cfg),
		MCPServers:          len(mcpServers(cfg)),
		Plugins:             len(pluginServers(cfg)),
		DBPath:              cfg.Storage.DBPath,
	}
	// 团队资产：未配置时 TeamDir 为空，界面显示「未配置」；配置了就读一次摘要。
	skillDirs := cfg.Agent.SkillDirsFor()
	if cfg.Team.Dir != "" {
		info.TeamDir = cfg.Team.Dir
		assets, terr := team.Discover(cfg.Team.Dir)
		if terr != nil {
			log.Warn("读取团队资产失败", "dir", cfg.Team.Dir, "error", terr)
		}
		if assets != nil {
			info.TeamPrompts = len(assets.Prompts)
			info.TeamSkills = len(assets.SkillNames())
			info.TeamMemory = assets.Memory != ""
			info.TeamDigest = assets.Digest
			skillDirs = append(append([]string(nil), skillDirs...), assets.SkillDirs...)
		}
	}
	if cfg.Team.Dir == "" && wd != "" {
		// 未配置 team.dir 时团队记忆落在项目内 .jiaoag/memory/team.md；
		// 这里只探测是否存在，供 /status 显示。
		if _, exists, terr := team.ReadMemory(wd, team.ProjectMemoryRel); terr != nil {
			log.Warn("读取项目团队记忆失败", "error", terr)
		} else if exists {
			info.TeamMemory = true
		}
	}
	ws, err := workspace.New(wd)
	if err != nil {
		return info
	}
	catalog, errs := skills.Load(skillDirs, wd)
	for _, e := range errs {
		log.Warn("技能库部分不可用", "err", e)
	}
	if catalog != nil {
		info.Skills = catalog.Len()
		for _, sk := range catalog.Skills() {
			if sk.Manual {
				info.ManualSkills++
			}
		}
	}
	info.BuiltinTools = len(builtinTools(ws, tools.RuntimeEnv{Backend: backend, Skills: catalog}, cfg))
	return info
}
