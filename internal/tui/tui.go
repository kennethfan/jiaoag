// Package tui 是 jiaoag 的终端客户端。
//
// M3 起它做三件事：自动建会话并订阅事件、把用户输入提交成任务、把流式
// 增量渲染成对话。渲染函数都是纯函数，便于在无终端环境里断言。
package tui

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/localshell"
	"github.com/kennethfan/jiaoag/internal/patch"
	"github.com/kennethfan/jiaoag/internal/protocol"
	"github.com/kennethfan/jiaoag/internal/version"
)

// Options 是连接参数与建会话参数。
type Options struct {
	URL       string
	Token     string
	Workspace string
	Provider  string
	Model     string
	// SessionID 非空时跳过建会话，直接订阅该会话（进程重启后用它回到现场）。
	SessionID string
	// InsecureTLS 跳过服务端证书校验，只用于自签证书的本机/内网部署。
	InsecureTLS bool
	// Roots 是要挂到新会话上的只读附加根（ADR-0036）。
	Roots []protocol.SessionRootPayload
	// Inline 关掉全屏：默认占满窗口、内容超出后自己滚（alt screen）；
	// 内联模式保留终端 scrollback，但状态栏会被历史推着走。
	Inline bool
	// Mouse 打开鼠标滚轮滚动（会占用终端原生选中，需要 shift 才复制）。
	Mouse bool
	// Local 非空时使用进程内传输：TUI 自己持有运行时，不连端口、不要令牌。
	// 返回错误就退回 Options.URL 的 WebSocket 路径（已有 serve 在跑时）。
	Local func() (Transport, protocol.HelloPayload, error)
}

type (
	connectedMsg struct {
		conn  Transport
		hello protocol.HelloPayload
	}
	connectErrMsg struct{ err error }
	envelopeMsg   struct{ env protocol.Envelope }
	closedMsg     struct{ err error }
	// localMsg 是 !命令 的一行输出或结束态。
	localMsg struct{ ev localshell.Event }
)

// Model 是 bubbletea 的顶层模型。
type Model struct {
	opts   Options
	conn   Transport
	status string

	sessionID string
	// restoring 表示已经发出 session.manage，正在等本目录的会话清单。
	// 首次连接会置位，拿到结果就清掉，避免误吃 /sessions 面板的回包。
	restoring bool
	// lastSeq 是本地已收到的最后一条持久事件序号。首次连接为 0（全量回放），
	// 断线重连从它之后增量回放；临时流式帧 seq=0，不推进它。
	lastSeq int64
	// quitArmed 表示「退出已确认过一次」：忙时按 ctrl+c 只提示，不直接退。
	quitArmed bool
	// quitting 表示用户已经决定退出：此后关闭传输导致的读错误不是断线。
	quitting bool
	// runTaskID 是正在执行（或等审批）的任务，esc 只取消它。提交排队任务时
	// 服务端回执里的 id 不能覆盖它，否则 esc 会取消错误的任务。
	runTaskID string
	// queue 是本会话排队中的任务，顺序即服务端 FIFO 执行顺序。它完全由
	// task.queued / task.status 事件重建，重连全量回放时也能还原。
	queue []queuedTask
	// queuePanel 非空表示队列面板打开：此时按键交给面板，不写输入行。
	queuePanel *queuePanelView
	// modelPanel 非空表示 /models 的模型选择面板打开，优先级高于输入行。
	modelPanel *modelPanelView
	// skillPanel 非空表示 /skill 的技能选择面板打开。
	skillPanel *skillPanelView
	// mcpPanel 非空表示 /mcp 的 MCP server 面板打开（只读）。
	mcpPanel *mcpPanelView
	// procsPanel 非空表示 /ps 的后台进程面板打开。
	procsPanel *procsPanelView
	// statusPanel 非空表示 /status 的运行时自述面板打开（只读）。
	statusPanel *statusPanelView
	// usagePanel 表示 /usage 面板打开：本会话的用量与花费明细。
	usagePanel bool
	// 用量累计：任务数、输入/输出 token、按模型分组。只在任务终态累加。
	usageTasks   int
	usagePrompt  int
	usageOutput  int
	usageByModel map[string]*modelUsage
	// costUSD 是本次运行里本会话累计的花费（美元），按 provider 配置的单价
	// 折算；costKnown 表示会话的供应商有配价（没配就不显示，不猜）。
	costUSD   float64
	costKnown bool

	// hlCache 缓存代码块的高亮结果：View 每帧重排整段对话，没有缓存时
	// 一段长代码会被反复分词。
	hlCache map[string][]string
	// sideMCP 是右栏用的 MCP 连接快照：会话切换时自动拉一次（不启动进程）。
	sideMCP       []protocol.MCPServerInfo
	mcpFetching   bool
	mcpFetchedFor string
	mcpPanelAsked bool
	// sideInfo 是 /status 的数据源在右栏的缓存：策略、执行后端、写入审批、
	// 工具与插件计数。连接建立后自动拉一次，之后只在 /status 时刷新。
	sideInfo     *protocol.RuntimeInfoPayload
	infoFetching bool
	infoAsked    bool
	// turnStartedAt 是本轮开始的时刻，回合头据此显示耗时；turnModel 是本轮
	// 实际请求的模型（单次覆盖时与会话模型不同）。
	turnStartedAt time.Time
	turnModel     string
	// branch 是工作区的 git 分支，只在第一次渲染时读一次 .git/HEAD。
	branch        string
	branchChecked bool
	// folds 记住命令输出被折叠的尾部：点折叠行可以就地展开/收起。
	// 按文本定位而不是记行号——对话随时会被插入、裁头，行号不成立。
	folds []*outputFold
	// allowancePanel 非空表示 /allow 的本会话放行面板打开。
	allowancePanel *allowancePanelView
	// sessionsPanel 非空表示 /sessions 的会话管理面板打开。
	sessionsPanel *sessionsPanelView
	// tabs 是同窗口打开的多条会话；当前那条由 sessionID 指出，对话区只渲染它。
	tabs []*sessionTab
	// renamingSession 非空表示正在输入某会话的新标题：此时输入行的内容不是任务。
	renamingSession string
	sessionTitle    string
	sessionPrompt   string
	// user / role 来自握手（hello）：令牌绑定的显示名与角色；空表示未绑定。
	user string
	role string
	// forcedSkills 是用户点名、要随下一条任务提交的技能；提交后清空。
	forcedSkills []string
	// forcedModel 是 /model 选定的、只用于下一条任务的模型；提交后清空。
	forcedModel string
	// modelsForTask 标记正在等回包的模型列表用途：/model 只覆盖下一条任务。
	modelsForTask bool
	// completionSel / completionHidden 是斜杠命令补全浮层的状态：
	// 选中第几条，以及用户是否按过 esc 暂时关掉它。
	completionSel    int
	completionHidden bool
	// skillCatalog 是本会话可用的技能清单（来自服务端 skill.list）。
	// 只有「仅手动」的技能会进斜杠命令补全；缓存按会话记，切换标签后
	// 重新拉一次——项目级技能随工作区变化。
	skillCatalog        []protocol.SkillInfo
	skillCatalogSession string
	skillFetching       bool
	// skillPanelRequested 区分「用户按 /skill 要面板」与「会话建立时顺手拉
	// 清单缓存」：后者不该突然弹出一个面板盖住对话。
	skillPanelRequested bool
	sessionProvider     string
	sessionModel        string
	// sessionMode 是会话工作模式（plan / work / code，空=work）。
	sessionMode string
	// sessionOwner / sessionShared 描述这条会话归谁、是否对同工作区只读共享。
	// 共享会话对非所有者只读：输入与审批裁决都被挡在客户端（服务端同样会拒）。
	sessionOwner  string
	sessionShared bool
	taskID        string
	taskStatus    string
	round         int
	tokens        int
	// contextTokens/contextBudget 是最近一轮请求的上下文占用与预算（估算）。
	// 供应商不回「还剩多少上下文」，只能用本地估算器：它按字符类别加权，
	// 并用每轮 prompt_tokens 校准。
	contextTokens int
	contextBudget int

	// local 非空表示有 !命令 在本机执行中。它不经过服务端、不进审计、
	// 不受 exec.backend 沙箱约束；输出只留在对话区，模型看不到。
	local *localshell.Run
	// localLines/localOmitted 统计本次本地命令已渲染/被省略的显示行数。
	localLines   int
	localOmitted int

	dialog []string
	stream string
	// thought 是当前轮的思考内容（assistant.thinking）。它只用于展示，
	// 不回填给模型；thoughtFinal 表示这一轮正文已经开始、可以折叠。
	thought      string
	thoughtRound int
	thoughtFinal bool
	// thoughtMode 决定思考内容怎么显示：折叠成一行、限高窗口（默认）、全文。
	// 它是显示偏好，不影响落库的 assistant.thinking 事件。
	thoughtMode int
	// toolPending 记着每个工具调用那一行在对话里的位置与原文：结果回来时
	// 改写这一行（「⚙ 调用 · ✔ 12 ms」），而不是再补一行「↳ …」。
	toolPending map[string]*pendingTool
	// toolGroups 是同一轮连续工具调用的分组统计（见 toolgroup.go）。成员行
	// 与汇总行带私有前缀，渲染时按分组决定隐藏还是显示。
	toolGroups      map[string]*toolGroup
	toolGroupList   []*toolGroup
	toolGroupOf     map[string]*toolGroup
	toolGroupActive *toolGroup
	toolGroupSeq    int
	// taskStartedAt 是本次任务开始执行的时刻，终态时用来算总耗时。
	taskStartedAt time.Time
	// activity/activityAt 是「此刻在干什么」与它开始的时刻。状态栏据此显示
	// 已耗时——分得清「模型在思考」和「进程卡死了」。
	activity   string
	activityAt time.Time
	// ticking 表示耗时刷新计时器已经在跑，避免每次事件都再起一个。
	ticking bool
	input   string
	// history 是输入行 ↑/↓ 翻阅的本机历史（只在内存里，见 history.go）。
	history  historyState
	maxLines int

	// width/height 是当前终端尺寸（WindowSizeMsg 更新）。宽度决定折行，
	// 高度只在全屏时用来裁剪内容区：内联模式保留 scrollback，不该裁。
	width int
	// scroll 是全屏模式下从底部往回翻的行数；unseen 是翻页期间新增的行数。
	scroll int
	unseen int
	// mouse 决定是否向终端申请鼠标事件（滚轮 + 拖选复制）。
	mouse  bool
	height int
	// viewRows 是最近一帧排好版的屏幕行（纯文本 + 软折行分组）。鼠标框选
	// 靠它把屏幕坐标映射回文字，因此在 View() 里更新。
	viewRows []viewLine
	// sel 是正在拖拽的选区；松开左键即清空，不保留历史选区。
	sel selectionState
	// selectMode 是键盘选择模式（ctrl+y 进入）：光标在内容区移动，
	// 与鼠标框选共用同一套选区和复制逻辑，区别只是坐标用内容行号。
	selectMode bool
	keyCursor  cursor
	// contentRows 是最近一帧的完整内容行（未按视口裁剪），键盘选择用它
	// 做坐标空间——翻页时屏幕行号会变，内容行号不会。
	contentRows []viewLine
	// contentHeight 是最近一帧内容区能显示的行数，用来把光标滚回可视区。
	contentHeight int
	// notice 是状态栏右侧的临时提示（复制结果这类一次性反馈），
	// 下一次按键或开始新的框选就清掉：它不该占着对话区。
	notice    string
	noticeErr bool
	// help 打开键位面板；fullscreen 决定是否用 alternate screen（状态栏
	// 才会真正钉在终端底行）。两者都只是本地视图状态，不落库。
	help       bool
	fullscreen bool
	styler     styler

	// approval 非空表示有一个等裁决的变更提案：此时输入行让位给 diff 面板，
	// 除翻页与 y/a/n 之外的按键一律忽略，避免用户一边审 diff 一边打字。
	approval *approvalView
}

// approvalView 是审批面板的本地状态。kind=command 时展示 argv/cwd/后端，
// 不展示 diff。
type approvalView struct {
	id        string
	kind      string
	path      string
	diff      string
	truncated bool
	command   []string
	// shell 非空表示这条命令由系统 shell 解释，面板展示整条命令。
	shell     string
	cwd       string
	backend   string
	timeoutMS int64
	reason    string
	// scope 是「本会话内同类都批准」覆盖范围（来自 approval.requested），
	// 为空表示这次只能精确批准。面板据此把 a 键的真实含义写清楚。
	scope string
	// 外部工具（MCP）没有 diff / argv：面板展示来源、工具名与参数摘要。
	tool   string
	source string
	args   string
	// added/removed 是 diff 的规模，来自 patch.Stats：面板头上一行就能
	// 让人知道这次改动有多大，不必先翻到底。
	added   int
	removed int
	offset  int
	// 逐块选择：hunks 只在 diff 有 2 块及以上时才填。selectMode 打开后
	// 面板换成块列表，hunkSel 记录勾选状态，hunkCursor 是当前块。
	hunks      []patch.Hunk
	selectMode bool
	hunkSel    []bool
	hunkCursor int
	// collapsed 表示卡片被 esc 收起：审批仍然待处理，只是不占屏。
	// 状态栏照旧显示「等待审批」，再按 esc 展开。
	collapsed bool
	// focus 是三个按钮里当前获得焦点的那一个（0 批准一次 / 1 本会话 / 2 拒绝）。
	// tab 与 ←→ 改变它，enter 执行；y/a/n 仍然直达，不需要先移焦点。
	focus int
}

// 审批面板一次显示多少行 diff。
const (
	diffPanelHeight = 18
	diffPageStep    = diffPanelHeight - 2
)

// panelWidth 是对话区与面板的宽度（与分隔线一致）：超出的行必须折行，
// 否则一条 4 KB 的 argv token 会把整个终端布局冲垮。
const panelWidth = 72

// maxOutputPreviewLines 是命令输出在界面上最多占多少行。全文在日志里，
// 界面只负责让人看懂这次调用发生了什么（失败诊断、超时文案）。
const maxOutputPreviewLines = 12

// outputIndent 是命令类输出在对话区的缩进：工具结果与本地命令共用一套，
// 让人一眼分出「agent 干了什么」和「我敲的东西」。
const outputIndent = "  │ "

// localCommandLines 是一次 !命令 最多占多少显示行（折行后计）。超出后仍
// 继续消费事件但不再渲染，否则子进程会卡在写管道上。
const localCommandLines = 400

// New 构造客户端模型。
func New(opts Options) *Model {
	if opts.Workspace == "" {
		if wd, err := os.Getwd(); err == nil {
			opts.Workspace = wd
		}
	}
	return &Model{
		opts:       opts,
		status:     "连接中…",
		maxLines:   500,
		width:      100,
		height:     30,
		fullscreen: !opts.Inline,
		mouse:      opts.Mouse,
		styler:     newStyler(),
		sessionID:  opts.SessionID,
	}
}

// Init 立即发起连接。
func (m *Model) Init() tea.Cmd { return m.connectCmd() }

func (m *Model) connectCmd() tea.Cmd {
	opts := m.opts
	return func() tea.Msg {
		if opts.Local != nil {
			conn, hello, err := opts.Local()
			if err != nil {
				return connectErrMsg{err}
			}
			return connectedMsg{conn: conn, hello: hello}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn, hello, err := Dial(ctx, opts)
		if err != nil {
			return connectErrMsg{err}
		}
		return connectedMsg{conn: conn, hello: hello}
	}
}

// insecureHTTPClient 返回跳过证书校验的客户端。只由 -insecure 显式开启，
// 用于自签证书的本机或内网部署；默认仍走系统信任链。
func insecureHTTPClient() *http.Client {
	return &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}}
}

// Dial 建立连接并完成握手。
func Dial(ctx context.Context, opts Options) (Transport, protocol.HelloPayload, error) {
	dialOpts := &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + opts.Token}},
	}
	if opts.InsecureTLS {
		dialOpts.HTTPClient = insecureHTTPClient()
	}
	conn, _, err := websocket.Dial(ctx, opts.URL, dialOpts)
	if err != nil {
		return nil, protocol.HelloPayload{}, fmt.Errorf("连接 %s 失败: %w", opts.URL, err)
	}
	conn.SetReadLimit(4 << 20)

	var env protocol.Envelope
	if err := wsjson.Read(ctx, conn, &env); err != nil {
		conn.CloseNow()
		return nil, protocol.HelloPayload{}, fmt.Errorf("读取 hello 失败: %w", err)
	}
	if env.Type != protocol.TypeHello {
		conn.CloseNow()
		return nil, protocol.HelloPayload{}, fmt.Errorf("期待 hello，收到 %s", env.Type)
	}
	var hello protocol.HelloPayload
	if err := env.Decode(&hello); err != nil {
		conn.CloseNow()
		return nil, protocol.HelloPayload{}, err
	}
	if hello.ProtocolVersion != protocol.Version {
		conn.CloseNow()
		return nil, protocol.HelloPayload{}, fmt.Errorf("协议版本不匹配：服务端 %d，客户端 %d", hello.ProtocolVersion, protocol.Version)
	}

	ch, err := protocol.New(protocol.TypeClientHello, protocol.ClientHelloPayload{
		ClientVersion:   version.Version,
		ProtocolVersion: protocol.Version,
	})
	if err == nil {
		_ = wsjson.Write(ctx, conn, ch)
	}
	return newWSTransport(conn), hello, nil
}

func waitForEnvelope(conn Transport) tea.Cmd {
	return func() tea.Msg {
		if conn == nil {
			// 断线后 Model.conn 已经清空，但可能还有一帧在途（旧读协程已经
			// 交付、只是还没被 Update 处理）。没有这层保护，wsjson.Read 会在
			// nil 连接上解引用并把整个 TUI 打崩。
			return closedMsg{err: errors.New("未连接到服务端")}
		}
		env, err := conn.Read()
		if err != nil {
			return closedMsg{err}
		}
		return envelopeMsg{env}
	}
}

// sendCmd 在后台写一帧，避免阻塞 Update。
func sendCmd(conn Transport, typ string, payload any) tea.Cmd {
	return func() tea.Msg {
		env, err := protocol.New(typ, payload)
		if err != nil {
			return connectErrMsg{err}
		}
		// 断线后 Model.conn 会被清空：这里必须挡住 nil，
		// 否则 wsjson.Write 的空指针会把整个客户端崩掉。
		if conn == nil {
			return closedMsg{err: errors.New("未连接到服务端")}
		}
		if err := conn.Send(env); err != nil {
			return closedMsg{err}
		}
		return nil
	}
}

// taskSubmitPayload 组装一次提交：点名的技能只随这一条任务走，用完即清。
func (m *Model) taskSubmitPayload(text string) protocol.TaskSubmitPayload {
	p := protocol.TaskSubmitPayload{
		SessionID: m.sessionID,
		Text:      text,
		Skills:    m.forcedSkills,
	}
	if m.forcedModel != "" {
		p.Provider = m.sessionProvider
		p.Model = m.forcedModel
	}
	return p
}

// armTaskModel 把模型绑定到下一条任务。
//
// 刻意不改会话：用户往往只是想用便宜模型做一次检索，改会话会让后面的任务
// 都在不知情的情况下换了模型。
func (m *Model) armTaskModel(model string) {
	model = strings.TrimSpace(model)
	if model == "" {
		m.appendLine("模型名不能为空")
		return
	}
	m.forcedModel = model
	m.appendLine("下一条任务使用模型：" + modelLabel(m.sessionProvider, model) + "（提交后恢复会话默认）")
}

// startLocalCommand 在客户端本机执行 !命令。
//
// cwd 是 TUI 的工作区，环境变量原样继承：这条路径等价于用户在自己的终端
// 里敲命令，所以不审批、不审计，也不受 exec.backend 沙箱限制。
func (m *Model) startLocalCommand(text string) tea.Cmd {
	command := strings.TrimSpace(strings.TrimPrefix(text, "!"))
	if command == "" {
		m.appendLine("! 后面要跟命令，例如 !go test ./...")
		return nil
	}
	if m.local != nil {
		m.appendLine("上一个本地命令还在跑（ctrl+x 终止）")
		return nil
	}
	run := localshell.Start(localshell.Options{Workdir: m.opts.Workspace}, command)
	m.local = run
	m.localLines, m.localOmitted = 0, 0
	m.appendLine("! " + command)
	return waitLocalCommand(run)
}

// waitLocalCommand 取一条本地输出。每收到一条都要重新发起，直到 Done：
// 读端停下子进程就会阻塞在写管道上。
func waitLocalCommand(run *localshell.Run) tea.Cmd {
	return func() tea.Msg {
		if run == nil {
			return localMsg{ev: localshell.Event{Done: true}}
		}
		ev, ok := <-run.Events()
		if !ok {
			return localMsg{ev: localshell.Event{Done: true}}
		}
		return localMsg{ev: ev}
	}
}

// handleLocalCommand 把一行输出或结束态写进对话区。
func (m *Model) handleLocalCommand(ev localshell.Event) (tea.Model, tea.Cmd) {
	if !ev.Done {
		if m.localLines < localCommandLines {
			width := panelWidth - len([]rune(outputIndent))
			for _, chunk := range wrapText(ev.Text, width) {
				m.appendLine(outputIndent + chunk)
			}
			m.localLines++
		} else {
			// 超出展示上限后只计数、不渲染，但事件照读不误。
			m.localOmitted++
		}
		if m.local == nil {
			return m, nil
		}
		return m, waitLocalCommand(m.local)
	}

	m.local = nil
	omitted := m.localOmitted
	m.localLines, m.localOmitted = 0, 0

	var line string
	switch {
	case ev.TimedOut:
		line = fmt.Sprintf("  ↳ 超时 %s，已终止", shortDuration(ev.Duration))
	case ev.Stopped:
		line = fmt.Sprintf("  ↳ 已终止（%s）", shortDuration(ev.Duration))
	case ev.ExitCode < 0:
		line = fmt.Sprintf("  ↳ 未能执行（%s）", errText(ev.Err))
	default:
		line = fmt.Sprintf("  ↳ 退出码 %d（%s）", ev.ExitCode, shortDuration(ev.Duration))
	}
	if omitted > 0 {
		line += fmt.Sprintf(" · 省略 %d 行", omitted)
	}
	m.appendLine(line)
	return m, nil
}

func shortDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%d ms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

// handlePaste 把终端粘贴的内容塞进输入行。
//
// 输入行是单行：换行会被换成空格。多行提示词在 TUI 里本来就写不了，粘贴时
// 保留换行只会让渲染与提交后的显示对不上。面板打开时忽略——那时按键也进不了
// 输入行，粘贴不该是唯一的例外。
func (m *Model) handlePaste(content string) (tea.Model, tea.Cmd) {
	if m.modalOpen() {
		return m, nil
	}
	text := strings.ReplaceAll(content, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.ReplaceAll(text, "\n", " ")
	text = strings.ReplaceAll(text, "\t", " ")
	if text == "" {
		return m, nil
	}
	m.input += text
	m.completionSel = 0
	m.completionHidden = false
	return m, nil
}

// modalOpen 报告是否有面板占着键盘。
func (m *Model) modalOpen() bool {
	return m.approval != nil ||
		m.queuePanel != nil ||
		m.modelPanel != nil ||
		m.skillPanel != nil ||
		m.mcpPanel != nil ||
		m.procsPanel != nil ||
		m.allowancePanel != nil ||
		m.sessionsPanel != nil ||
		m.help
}

// blockKind 把一行历史归到「谁在说」：斑马底色按这个类别翻转。
//
// 续行（缩进的正文、工具输出）返回空串，沿用上一块的底色；轮次分隔线是
// 结构标记而不是内容，单独一类，不参与交替。
func blockKind(line string) string {
	trimmed := strings.TrimLeft(line, " ")
	switch {
	case strings.HasPrefix(trimmed, "› "):
		return "prompt"
	case strings.HasPrefix(trimmed, "jiaoag:"):
		return "assistant"
	case strings.HasPrefix(trimmed, "⚙"):
		return "tool"
	case strings.HasPrefix(trimmed, "── "):
		return "meta"
	default:
		return ""
	}
}

// contentPadding 是对话正文左右各留的空白列数，contentIndent 是据此得到的缩进。
//
// 只作用于内容区：面板与状态栏自己有内边距，再缩一次会显得飘。
const contentPadding = 2

var contentIndent = strings.Repeat(" ", contentPadding)

// Update 处理按键、连接结果与后续帧。
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return m.handleKey(msg)

	case tea.PasteMsg:
		return m.handlePaste(msg.Content)

	case connectedMsg:
		m.conn = msg.conn
		m.user = msg.hello.User
		m.role = msg.hello.Role
		m.status = fmt.Sprintf("已连接 %s · 服务端 %s", m.opts.URL, msg.hello.ServerVersion)
		// 右栏要显示运行约束（策略 / 执行后端 / 写入审批）：连上就问一次，
		// 这些值在进程生命周期内不会变，失败也不影响对话。
		cmds := []tea.Cmd{waitForEnvelope(m.conn)}
		if !m.infoFetching && m.sideInfo == nil {
			m.infoFetching = true
			cmds = append(cmds, sendCmd(m.conn, protocol.TypeRuntimeInfo, struct{}{}))
		}
		if m.sessionID != "" {
			// 断线重连 / --session 恢复：从本地最后一条持久事件之后增量回放。
			//
			// 首次连接（lastSeq=0）仍走全量重放。增量时保留历史与队列视图，
			// 但要清掉两样不入库的本地状态：半截流式文本，以及旧审批面板
			// （它可能已在断线期间被裁决，由快照重新填充真正待审批的那些）。
			from := m.lastSeq
			if from == 0 {
				m.resetView()
			} else {
				m.stream = ""
				m.approval = nil
			}
			cmds = append(cmds, sendCmd(m.conn, protocol.TypeEventSubscribe, protocol.EventSubscribePayload{
				SessionID: m.sessionID,
				FromSeq:   from,
				Batch:     true,
			}))
			return m, tea.Batch(cmds...)
		}
		m.resetView()
		m.sessionID = ""
		// 先问服务端本目录有哪些会话：有就把它们全开成标签并接到最近的那条，
		// 没有才新建。每次启动都新建会让历史会话变成一堆看不见的孤儿。
		m.restoring = true
		m.status = "正在载入本目录的会话…"
		cmds = append(cmds, sendCmd(m.conn, protocol.TypeSessionManage, protocol.SessionManagePayload{Workspace: m.opts.Workspace}))
		return m, tea.Batch(cmds...)

	case envelopeMsg:
		next := m.handleEnvelope(msg.env)
		cmds := make([]tea.Cmd, 0, 3)
		if next != nil {
			cmds = append(cmds, next)
		}
		// 断线可能已经处理过：迟到的事件帧仍要渲染，但不能再拿 nil 连接
		// 续读下一帧。
		if m.conn != nil {
			cmds = append(cmds, waitForEnvelope(m.conn))
		}
		// 任务在跑时让状态栏的耗时每秒走一格。
		if m.activity != "" && !m.ticking {
			m.ticking = true
			cmds = append(cmds, tickCmd())
		}
		return m, tea.Batch(cmds...)

	case tickMsg:
		if m.activity == "" {
			m.ticking = false
			return m, nil
		}
		return m, tickCmd()

	case localMsg:
		return m.handleLocalCommand(msg.ev)

	case closedMsg:
		// 连接已死，留着指针只会让后续 sendCmd 往一条废连接上写。
		m.conn = nil
		m.skillFetching = false
		if m.quitting {
			// 主动退出时关闭传输会让在途读立刻返回错误：这不是断线，
			// 不能再往对话里写一行「连接断开」吓人。
			return m, nil
		}
		m.status = "连接已断开（ctrl+r 重连 / ctrl+c 退出）"
		m.appendLine("连接断开：" + errText(msg.err))
		return m, nil

	case tea.MouseClickMsg:
		return m.handleMousePress(msg)

	case tea.MouseMotionMsg:
		return m.handleMouseDrag(msg)

	case tea.MouseReleaseMsg:
		return m.handleMouseRelease(msg)

	case clipboardMsg:
		return m.handleClipboard(msg)

	case tea.MouseWheelMsg:
		if !m.fullscreen {
			return m, nil
		}
		n := 3
		switch msg.Button {
		case tea.MouseWheelUp:
			m.scroll += n
		case tea.MouseWheelDown:
			m.scroll -= n
			if m.scroll < 0 {
				m.scroll = 0
			}
		default:
			return m, nil
		}
		if m.scroll == 0 {
			m.unseen = 0
		}
		return m, nil
	case tea.WindowSizeMsg:
		if msg.Width > 0 {
			m.width = msg.Width
		}
		if msg.Height > 0 {
			m.height = msg.Height
		}
		return m, nil

	case connectErrMsg:
		m.status = "连接失败（ctrl+r 重试 / ctrl+c 退出）"
		m.appendLine(errText(msg.err))
		return m, nil
	}
	return m, nil
}

func (m *Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.Keystroke()
	// 一次性提示只活到下一次按键：它回答的是「刚才那下成了没有」。
	m.notice = ""
	m.noticeErr = false
	// ctrl+c 是退出入口：审批面板也不能把用户困在界面里。但正在跑任务时
	// 先确认一次——内嵌模式下退出等于关掉整个运行时，不能靠手滑承担。
	if key == "ctrl+c" {
		return m.requestQuit()
	}
	// ctrl+f 切全屏：全屏时状态栏才真正钉在终端底行，代价是退出后没有
	// scrollback。属于显示偏好，任何面板打开时都可以切。
	// ctrl+o 展开/收起最近一组工具活动：鼠标点汇总行只有"知道点哪儿"的人
	// 才会用，键盘要有一条可发现的路。
	if key == "ctrl+o" {
		m.toggleLastToolGroup()
		return m, nil
	}
	if key == "ctrl+t" {
		// 三态循环：窗口 → 全文 → 折叠成一行 → 窗口。默认给窗口：
		// 思考是解释「为什么这么做」的旁注，但完全藏起来又看不出模型在干什么。
		if m.thought != "" {
			m.thoughtMode = (m.thoughtMode + 1) % 3
		}
		return m, nil
	}
	if key == "ctrl+f" {
		m.fullscreen = !m.fullscreen
		if !m.fullscreen {
			// 选择模式的坐标依赖固定视口，切回内联就退出。
			m.exitSelectMode()
		}
		return m, nil
	}
	// ctrl+x 只终止本机命令：它是用户自己敲的，随时可以叫停，不该被
	// 审批面板或会话状态挡住。
	if key == "ctrl+x" {
		if m.local == nil {
			return m, nil
		}
		m.local.Stop()
		m.appendLine("正在终止本地命令…")
		return m, nil
	}
	if m.approval != nil {
		return m.handleApprovalKey(key)
	}
	if m.queuePanel != nil {
		return m.handleQueueKey(key)
	}
	if m.modelPanel != nil {
		return m.handleModelKey(key)
	}
	if m.skillPanel != nil {
		return m.handleSkillKey(key)
	}
	if m.mcpPanel != nil {
		return m.handleMCPKey(key)
	}
	if m.allowancePanel != nil {
		return m.handleAllowanceKey(key)
	}
	if m.procsPanel != nil {
		return m.handleProcsKey(key)
	}
	if m.usagePanel {
		return m.handleUsageKey(key)
	}
	if m.statusPanel != nil {
		return m.handleStatusKey(key)
	}
	if m.sessionsPanel != nil {
		return m.handleSessionsKey(key)
	}
	// 键盘选择模式（ctrl+y）：模态。此刻按键语义是「在对话里定位」，
	// 不该穿透到输入行——否则 j/k 会往输入框里塞字母。
	if m.selectMode {
		return m.handleSelectKey(key)
	}
	if key == "ctrl+y" {
		return m.enterSelectMode()
	}
	if m.help {
		// 帮助是覆盖层：除了 ctrl+c / ctrl+f 与关闭键，其余按键都不该穿透。
		switch key {
		case "?", "esc":
			m.help = false
		}
		return m, nil
	}
	// 斜杠命令补全：浮层打开时先吃导航键，其余按键继续当普通输入。
	if cmd, handled := m.handleCompletionKey(key); handled {
		return m, cmd
	}
	switch key {
	case "pgup", "pgdown", "ctrl+u", "ctrl+d", "home", "end":
		// 只有全屏才需要自己滚：内联模式交给终端 scrollback。
		if !m.fullscreen {
			return m, nil
		}
		page := m.height - 8
		if page < 5 {
			page = 5
		}
		switch key {
		case "pgup":
			m.scroll += page
		case "pgdown":
			m.scroll -= page
		case "ctrl+u":
			m.scroll += page / 2
		case "ctrl+d":
			m.scroll -= page / 2
		case "home":
			// 回到最早的一屏：scroll 会被 View 夹到内容长度。
			m.scroll = len(m.dialog)
		case "end":
			m.scroll = 0
			m.unseen = 0
		}
		if m.scroll < 0 {
			m.scroll = 0
		}
		if m.scroll == 0 {
			m.unseen = 0
		}
		return m, nil
	case "up":
		// 补全浮层打开时 ↑ 由它吃掉，走不到这里。
		if text, ok := m.history.prev(m.input); ok {
			m.input = text
			m.resetCompletion()
		}
		return m, nil
	case "down":
		if text, ok := m.history.next(); ok {
			m.input = text
			m.resetCompletion()
		}
		return m, nil
	case "?":
		m.help = true
		return m, nil
	case "ctrl+n":
		return m.cycleTab(1)
	case "ctrl+p":
		return m.cycleTab(-1)
	case "ctrl+w":
		return m.closeCurrentTab()
	case "shift+tab":
		return m.cycleMode()
	case "ctrl+q":
		if len(m.queue) == 0 {
			m.appendLine("队列为空：当前没有排队任务")
			return m, nil
		}
		m.queuePanel = &queuePanelView{}
		return m, nil
	case "esc":
		if m.renamingSession != "" {
			m.renamingSession = ""
			m.input = ""
			m.appendLine("已取消改名")
			return m, nil
		}
		// 有任务在跑时 esc 是取消，否则退出：避免误按把界面关掉。
		// 只认正在执行/等审批的那个 id，排队任务不能在这里被误取消。
		if m.runTaskID != "" {
			return m, sendCmd(m.conn, protocol.TypeTaskCancel, protocol.TaskCancelPayload{
				SessionID: m.sessionID,
				TaskID:    m.runTaskID,
			})
		}
		m.close()
		return m, tea.Quit
	case "ctrl+r":
		m.close()
		m.status = "重连中…"
		return m, m.connectCmd()
	case "enter":
		text := strings.TrimSpace(m.input)
		// 改名优先：此刻输入行装的是标题，不是要提交的任务。空标题表示清掉。
		if m.renamingSession != "" {
			return m, m.finishRename(text)
		}
		if text == "" {
			return m, nil
		}
		// !命令 在客户端本机执行：不需要会话，服务端没连上也能用。
		if strings.HasPrefix(text, "!") {
			m.input = ""
			m.history.add(text)
			return m, m.startLocalCommand(text)
		}
		// /exit 与 ctrl+c 等价：断线或没会话时也得能走，所以放在会话检查之前。
		if text == "/exit" || text == "/quit" {
			m.input = ""
			return m.requestQuit()
		}
		// 共享给别人的会话对自己也是只读的（当前用户不是所有者）：输入框不发请求。
		if m.readOnlyView() && !strings.HasPrefix(text, "/") {
			m.appendLine("⚠ 只读查看：共享会话不能提交任务；需要操作请让所有者切回账号或开自己的会话")
			return m, nil
		}
		if m.sessionID == "" {
			// 静默丢弃最让人困惑：至少说一句「还没连上」，输入保留方便重试。
			m.appendLine("⚠ 尚未建立会话（正在连接），稍后再提交")
			return m, nil
		}
		// 「/技能名 问题」是仅手动技能的命令式入口：带问题一步提交，
		// 不带问题则先武装，等用户输入问题后按 enter。内置命令优先，
		// 所以这段必须排在 /models、/model 等判断之前也不会抢它们的名字。
		if name, rest, ok := m.skillCommand(text); ok {
			m.input = ""
			if rest == "" {
				m.armSkill(name)
				return m, nil
			}
			m.history.add(text)
			m.forcedSkills = []string{name}
			payload := m.taskSubmitPayload(rest)
			m.forcedSkills = nil
			m.forcedModel = ""
			return m, sendCmd(m.conn, protocol.TypeTaskSubmit, payload)
		}
		if text == "/models" {
			m.input = ""
			m.modelsForTask = false
			m.appendLine("正在获取模型列表…")
			return m, sendCmd(m.conn, protocol.TypeProviderModels, protocol.ProviderModelsPayload{
				SessionID: m.sessionID,
			})
		}
		// /model 只覆盖下一条任务：带参数直接绑定，否则开面板选。
		if text == "/model" || strings.HasPrefix(text, "/model ") {
			m.input = ""
			if name := strings.TrimSpace(strings.TrimPrefix(text, "/model")); name != "" {
				m.armTaskModel(name)
				return m, nil
			}
			m.modelsForTask = true
			m.appendLine("正在获取模型列表…")
			return m, sendCmd(m.conn, protocol.TypeProviderModels, protocol.ProviderModelsPayload{
				SessionID: m.sessionID,
			})
		}
		// /skill 选择下一条任务要加载的技能：带参数就直接点名，否则开面板。
		if text == "/skill" || strings.HasPrefix(text, "/skill ") {
			m.input = ""
			if name := strings.TrimSpace(strings.TrimPrefix(text, "/skill")); name != "" {
				m.armSkill(name)
				return m, nil
			}
			m.appendLine("正在获取技能列表…")
			m.skillPanelRequested = true
			return m, sendCmd(m.conn, protocol.TypeSkillList, protocol.SkillListPayload{
				SessionID: m.sessionID,
			})
		}
		// /mcp 只读展示当前工作区的 MCP server：起了哪些、各几个工具、什么信任级别。
		if text == "/mcp" {
			m.input = ""
			m.mcpPanelAsked = true
			m.appendLine("正在获取 MCP server 列表…")
			return m, sendCmd(m.conn, protocol.TypeMCPList, protocol.MCPListPayload{
				SessionID: m.sessionID,
			})
		}
		// /ps 列出后台进程：故意跨会话，否则属主失联的孤儿永远看不到。
		if text == "/allow" {
			m.input = ""
			m.appendLine("正在获取本会话的放行列表…")
			return m, sendCmd(m.conn, protocol.TypeAllowanceList,
				protocol.AllowanceListPayload{SessionID: m.sessionID})
		}
		if text == "/ps" {
			m.input = ""
			m.appendLine("正在获取后台进程…")
			return m, sendCmd(m.conn, protocol.TypeProcList, protocol.ProcListPayload{})
		}
		// /usage 是本会话的用量与花费明细：数据在本地累计，不需要服务端。
		if text == "/usage" {
			m.input = ""
			m.usagePanel = true
			return m, nil
		}
		// /status 只读自述：策略、后端、写入审批、预算与工具来源。
		if text == "/status" {
			m.input = ""
			m.infoAsked = true
			m.appendLine("正在获取运行时信息…")
			return m, sendCmd(m.conn, protocol.TypeRuntimeInfo, struct{}{})
		}
		// /sessions 打开会话管理面板：只看本工作区，能切换、改名、删除。
		if text == "/new" {
			m.input = ""
			m.appendLine("正在新建会话…")
			return m, sendCmd(m.conn, protocol.TypeSessionCreate, protocol.SessionCreatePayload{
				Workspace: m.opts.Workspace,
				Roots:     m.opts.Roots,
				Provider:  m.opts.Provider,
				Model:     m.opts.Model,
			})
		}
		if text == "/sessions" {
			m.input = ""
			m.appendLine("正在获取会话列表…")
			return m, sendCmd(m.conn, protocol.TypeSessionManage, protocol.SessionManagePayload{
				SessionID: m.sessionID,
			})
		}
		// /mode [plan|work|code] 切换工作模式；不带参数显示当前档位与用法。
		if text == "/mode" || strings.HasPrefix(text, "/mode ") {
			name := strings.TrimSpace(strings.TrimPrefix(text, "/mode"))
			m.input = ""
			if name == "" {
				m.appendLine("当前模式：" + modeLabel(m.sessionMode) +
					"（/mode plan 计划 · /mode work 工作 · /mode code 代码，shift+tab 循环）")
				return m, nil
			}
			return m.setMode(name)
		}
		// /share 把当前会话只读共享给同工作区成员；/unshare 撤回。
		if text == "/share" || text == "/unshare" {
			m.input = ""
			if m.sessionID == "" {
				m.appendLine("⚠ 尚未建立会话（正在连接），稍后再共享")
				return m, nil
			}
			shared := text == "/share"
			if m.sessionShared == shared {
				if shared {
					m.appendLine("当前会话已经处于共享状态")
				} else {
					m.appendLine("当前会话没有共享")
				}
				return m, nil
			}
			return m, sendCmd(m.conn, protocol.TypeSessionShare, protocol.SessionSharePayload{
				SessionID: m.sessionID,
				Shared:    shared,
			})
		}
		// /prompt <要求> 设置本会话的附加系统提示；不带参数显示当前值，"-" 清空。
		if text == "/prompt" || strings.HasPrefix(text, "/prompt ") {
			body := strings.TrimSpace(strings.TrimPrefix(text, "/prompt"))
			m.input = ""
			if body == "" {
				if m.sessionPrompt == "" {
					m.appendLine("本会话没有附加提示：输入 /prompt <要求> 设置，/prompt - 清空")
				} else {
					m.appendLine("本会话的附加提示：" + m.sessionPrompt)
				}
				return m, nil
			}
			if body == "-" {
				body = ""
			}
			return m, sendCmd(m.conn, protocol.TypeSessionPrompt, protocol.SessionPromptPayload{
				SessionID: m.sessionID,
				Text:      body,
			})
		}
		// /team-remember <内容> 直接追加一条团队记忆（配了 team.dir 写团队目录，
		// 否则写工作区 .jiaoag/memory/team.md）；人类显式命令即为授权。
		if text == "/team-remember" || strings.HasPrefix(text, "/team-remember ") {
			body := strings.TrimSpace(strings.TrimPrefix(text, "/team-remember"))
			m.input = ""
			if body == "" {
				m.appendLine("用法：/team-remember <要追加的团队记忆>")
				return m, nil
			}
			if m.readOnlyView() {
				m.appendLine("⚠ 只读查看：共享会话不能改团队记忆")
				return m, nil
			}
			return m, sendCmd(m.conn, protocol.TypeTeamRemember, protocol.TeamRememberPayload{
				SessionID: m.sessionID,
				Text:      body,
			})
		}
		// /rename <标题> 直接改当前会话；不带参数则把现标题填进输入行，
		// 免去为一句话去开面板再退出来。
		if text == "/rename" || strings.HasPrefix(text, "/rename ") {
			title := strings.TrimSpace(strings.TrimPrefix(text, "/rename"))
			if title == "" {
				m.renamingSession = m.sessionID
				m.input = m.sessionTitle
				m.appendLine("输入新标题后按 enter 保存（esc 取消）")
				return m, nil
			}
			m.renamingSession = m.sessionID
			return m, m.finishRename(title)
		}
		// /trust 确认当前工作区的项目级扩展（AGENTS.md、.jiaoag/、.agents/skills）。
		if text == "/roots" {
			m.input = ""
			if len(m.opts.Roots) == 0 {
				m.appendLine("没有附加根：启动时用 -root alias=path 挂载（只读）")
			} else {
				m.appendLine(fmt.Sprintf("附加根 %d 个（只读）：", len(m.opts.Roots)))
				for _, r := range m.opts.Roots {
					m.appendLine(fmt.Sprintf("  %s → %s", r.Alias, r.Path))
				}
			}
			return m, nil
		}
		if text == "/trust" {
			m.input = ""
			m.appendLine("正在确认项目级扩展…")
			return m, sendCmd(m.conn, protocol.TypeProjectTrust, protocol.ProjectActionPayload{
				SessionID: m.sessionID,
			})
		}
		if text == "/untrust" {
			m.input = ""
			m.appendLine("正在撤销项目级扩展的信任…")
			return m, sendCmd(m.conn, protocol.TypeProjectRevoke, protocol.ProjectActionPayload{
				SessionID: m.sessionID,
			})
		}
		// 运行中也可以提交：服务端会把它排到队尾，会话内仍是串行执行。
		//
		// 提问不回显在这里：它由 task.queued 事件统一渲染，否则断线重连后的
		// 全量重放会缺用户原话，而实时提交又会打两遍。
		payload := m.taskSubmitPayload(text)
		m.input = ""
		m.history.add(text)
		m.forcedSkills = nil
		m.forcedModel = ""
		return m, sendCmd(m.conn, protocol.TypeTaskSubmit, payload)
	case "backspace":
		if m.input != "" {
			_, size := utf8.DecodeLastRuneInString(m.input)
			m.input = m.input[:len(m.input)-size]
		}
		m.resetCompletion()
		m.history.reset()
		return m, nil
	case "space":
		m.input += " "
		m.resetCompletion()
		m.history.reset()
		return m, nil
	}
	if r, ok := printableRune(msg); ok {
		m.input += string(r)
		m.resetCompletion()
		m.history.reset()
	}
	return m, nil
}

// printableRune 取这次按键应当插入的字符。
//
// 不能直接用 Keystroke()：终端把大写字母报成「shift + a」，
// Keystroke() 返回 "shift+A"（不止一个字符），而按 rune 计数是否等于 1
// 判断的写法会把所有大写字母都丢掉。
func printableRune(msg tea.KeyPressMsg) (rune, bool) {
	if msg.Mod.Contains(tea.ModCtrl) || msg.Mod.Contains(tea.ModAlt) ||
		msg.Mod.Contains(tea.ModSuper) || msg.Mod.Contains(tea.ModHyper) ||
		msg.Mod.Contains(tea.ModMeta) {
		return 0, false
	}
	if rs := []rune(msg.Text); len(rs) == 1 && unicode.IsPrint(rs[0]) {
		return rs[0], true
	}
	if msg.Code >= 0x20 && msg.Code != 0x7f && unicode.IsPrint(msg.Code) {
		return msg.Code, true
	}
	return 0, false
}

func (m *Model) handleEnvelope(env protocol.Envelope) tea.Cmd {
	switch env.Type {
	case protocol.TypeEventSnapshot:
		var p protocol.EventSnapshotPayload
		if err := env.Decode(&p); err != nil {
			return nil
		}
		if p.Reset {
			// 本地 seq 超过服务端 head：两边不是同一份日志，只能从头来。
			m.resetView()
			return sendCmd(m.conn, protocol.TypeEventSubscribe, protocol.EventSubscribePayload{
				SessionID: m.sessionID,
				FromSeq:   0,
				Batch:     true,
			})
		}
		for _, ev := range p.Pending {
			if ev.Kind != string(domain.EventApprovalRequested) {
				continue
			}
			var a domain.ApprovalRequestedPayload
			if err := json.Unmarshal(ev.Payload, &a); err == nil {
				// 不写提示行：历史里可能已经有这条请求的提示，面板才是事实。
				m.showApprovalRequest(a, false)
			}
		}
		return nil

	case protocol.TypeSessionManageResult:
		var p protocol.SessionManageResultPayload
		if err := env.Decode(&p); err != nil {
			return nil
		}
		if m.restoring {
			m.restoring = false
			return m.restoreWorkspaceSessions(p.Sessions)
		}
		if len(p.Sessions) == 0 {
			m.appendLine("这个工作区还没有会话")
			return nil
		}
		m.sessionsPanel = newSessionsPanel(p.Sessions, m.sessionID)
		return nil

	case protocol.TypeSessionPrompted:
		var p protocol.SessionPayload
		if err := env.Decode(&p); err == nil {
			m.sessionPrompt = p.PromptAppend
			if p.PromptAppend == "" {
				m.appendLine("会话附加提示已清空")
			} else {
				m.appendLine("会话附加提示已更新（之后的任务生效）：" + compactPrompt(p.PromptAppend))
			}
		}
		return nil

	case protocol.TypeTeamRemembered:
		var p protocol.TeamRememberedPayload
		if err := env.Decode(&p); err == nil {
			m.appendLine("已追加到 " + p.Path + "：" + p.Entry)
		}
		return nil

	case protocol.TypeSessionRenamed:
		var p protocol.SessionPayload
		if err := env.Decode(&p); err == nil {
			if p.ID == m.sessionID {
				m.sessionTitle = p.Title
				m.retitleSessionHeadline(p.Title)
			}
			m.setTabTitle(p.ID, p.Title)
			if p.Title == "" {
				m.appendLine("标题已清空")
			} else {
				m.appendLine("标题已改为：" + p.Title)
			}
		}
		return nil

	case protocol.TypeSessionDeleted:
		var p protocol.SessionDeletedPayload
		if err := env.Decode(&p); err != nil {
			return nil
		}
		m.removeTab(p.SessionID)
		m.forgetSession(p.SessionID)
		m.appendLine("已删除会话 " + shortID(p.SessionID))
		if p.SessionID == m.sessionID {
			// 当前会话被删：界面不能指着一个不存在的 id，直接开一条新的。
			// 先清 id 再 resetView：resetView 不清 sessionID，留着它会让下一条
			// 任务的 session_id 指向已删除的会话。
			m.sessionID = ""
			m.sessionTitle = ""
			m.resetView()
			m.appendLine("当前会话已删除，新建会话")
			return sendCmd(m.conn, protocol.TypeSessionCreate, protocol.SessionCreatePayload{
				Workspace: m.opts.Workspace,
				Roots:     m.opts.Roots,
				Provider:  m.opts.Provider,
				Model:     m.opts.Model,
			})
		}
		return nil

	case protocol.TypeSessionCreated:
		var p protocol.SessionPayload
		if err := env.Decode(&p); err == nil {
			// 已有会话时这是「再开一条」：先把当前那条的标签状态存好，
			// 再清视图切过去，否则新会话的对话会接在旧会话后面。
			if m.sessionID != "" && m.sessionID != p.ID {
				m.syncCurrentTab()
				m.resetView()
			}
			m.sessionID = p.ID
			m.sessionTitle = p.Title
			m.sessionPrompt = p.PromptAppend
			m.sessionProvider, m.sessionModel = p.Provider, p.Model
			m.sessionMode = p.Mode
			m.sessionOwner, m.sessionShared = p.Owner, p.Shared
			m.status = fmt.Sprintf("会话 %s · %s", p.ID, p.Workspace)
			m.openTab(p.ID, p.Title, p.Provider, p.Model)
			m.setTabMode(p.ID, p.Mode)
			m.setTabShare(p.ID, p.Shared, p.Owner)
			m.appendLine(sessionHeadline("已进入会话", p.Title))
			if p.Model != "" {
				m.appendLine("模型：" + modelLabel(p.Provider, p.Model))
			}
			m.noteProject(p.Project)
		}
		// 订阅与技能清单在一个命令里顺序写（斜杠补全要用「仅手动」技能名）。
		return m.switchSessionCmd("", protocol.EventSubscribePayload{
			SessionID: m.sessionID,
			FromSeq:   0,
			Batch:     true,
		})

	case protocol.TypeSessionUpdated:
		var p protocol.SessionPayload
		if err := env.Decode(&p); err == nil {
			m.sessionProvider, m.sessionModel = p.Provider, p.Model
			if p.Mode != "" {
				m.sessionMode = p.Mode
				m.setTabMode(p.ID, p.Mode)
			}
			// 共享开关回执也走 session.updated：只在真的变了时说一声（模型切换
			// 也会回这一帧，不能每次都打印共享）。
			if p.Shared != m.sessionShared {
				if p.Shared {
					m.appendLine("会话已共享：同工作区成员只读可见（/unshare 撤回）")
				} else {
					m.appendLine("已取消共享")
				}
			}
			m.sessionOwner, m.sessionShared = p.Owner, p.Shared
			m.setTabShare(p.ID, p.Shared, p.Owner)
		}
		return nil

	case protocol.TypeSessionModeSet:
		var p protocol.SessionPayload
		if err := env.Decode(&p); err == nil {
			m.sessionMode = p.Mode
			m.setTabMode(p.ID, p.Mode)
			m.appendLine("模式已切换：" + modeLabel(p.Mode))
		}
		return nil

	case protocol.TypeProjectTrusted:
		var p protocol.ProjectStatusPayload
		if err := env.Decode(&p); err != nil {
			return nil
		}
		if p.Project.Trusted {
			m.appendLine("✔ 已信任项目级扩展：" + p.Project.Summary + "（下一条任务生效）")
			for _, prompt := range p.Project.Prompts {
				m.appendLine("  · 提示 " + prompt)
			}
			for _, srv := range p.Project.Servers {
				m.appendLine("  · MCP " + srv)
			}
		} else {
			m.appendLine("已撤销项目级扩展信任，下一条任务起不再加载")
		}
		return nil

	case protocol.TypeProviderModelsResult:
		var p protocol.ProviderModelsResultPayload
		if err := env.Decode(&p); err != nil {
			return nil
		}
		if len(p.Models) == 0 {
			m.appendLine("供应商没有返回可用模型")
			return nil
		}
		current := m.sessionModel
		if m.modelsForTask && m.forcedModel != "" {
			current = m.forcedModel
		}
		m.modelPanel = newModelPanelFor(p.Models, current, p.Source, m.modelsForTask)
		m.modelsForTask = false
		return nil

	case protocol.TypeSkillListResult:
		var p protocol.SkillListResultPayload
		if err := env.Decode(&p); err != nil {
			m.skillFetching = false
			return nil
		}
		// 顺带缓存整份清单：斜杠命令补全只取其中的「仅手动」技能。
		// 结果可能属于切换前的会话，只认当前会话，避免把别人的工作区
		// 技能名挂到当前补全上。
		m.skillFetching = false
		if env.SessionID == "" || env.SessionID == m.sessionID {
			m.skillCatalog = p.Skills
			m.skillCatalogSession = m.sessionID
		}
		if !m.skillPanelRequested {
			// 会话建立时的自动拉取：只更新补全缓存，不打断对话。
			return nil
		}
		m.skillPanelRequested = false
		if len(p.Skills) == 0 {
			m.appendLine("技能库为空：检查 agent.skills 与 skills_dirs")
			return nil
		}
		armed := ""
		if len(m.forcedSkills) > 0 {
			armed = m.forcedSkills[0]
		}
		m.skillPanel = newSkillPanel(p.Skills, armed)
		return nil

	case protocol.TypeMCPListResult:
		var p protocol.MCPListResultPayload
		if err := env.Decode(&p); err != nil {
			return nil
		}
		m.mcpFetching = false
		// 会话级快照：右栏一直显示它，/mcp 只是同一个数据源的详细视图。
		m.sideMCP = p.Servers
		m.mcpFetchedFor = m.sessionID
		asked := m.mcpPanelAsked
		m.mcpPanelAsked = false
		if !asked {
			return nil
		}
		if len(p.Servers) == 0 {
			m.appendLine("没有配置 MCP server：检查 mcp.servers 或工作区的 .jiaoag/mcp.yaml")
			return nil
		}
		m.mcpPanel = newMCPPanel(p.Servers)
		return nil

	case protocol.TypeAllowanceListResult:
		var p protocol.AllowanceListResultPayload
		if err := env.Decode(&p); err != nil {
			return nil
		}
		m.allowancePanel = nil
		if len(p.Entries) == 0 {
			m.appendLine("本会话没有放行记录：每次审批都会单独询问")
			return nil
		}
		m.allowancePanel = newAllowancePanel(p.Entries)
		return nil

	case protocol.TypeAllowanceRevoked:
		var p protocol.AllowanceRevokedPayload
		if err := env.Decode(&p); err != nil {
			return nil
		}
		if p.Removed {
			m.appendLine("已撤销放行：" + shortID(p.Key))
		} else {
			m.appendLine("这条放行已经不存在（可能已过期）")
		}
		return sendCmd(m.conn, protocol.TypeAllowanceList,
			protocol.AllowanceListPayload{SessionID: m.sessionID})

	case protocol.TypeProcListResult:
		var p protocol.ProcListResultPayload
		if err := env.Decode(&p); err != nil {
			return nil
		}
		if len(p.Procs) == 0 {
			m.procsPanel = nil
			m.allowancePanel = nil
			m.appendLine("没有后台进程")
			return nil
		}
		m.procsPanel = newProcsPanel(p.Procs)
		return nil

	case protocol.TypeRuntimeInfoResult:
		var p protocol.RuntimeInfoPayload
		if err := env.Decode(&p); err != nil {
			m.appendLine("读取运行时信息失败：" + err.Error())
			return nil
		}
		m.infoFetching = false
		m.sideInfo = &p
		asked := m.infoAsked
		m.infoAsked = false
		if !asked {
			return nil
		}
		m.statusPanel = newStatusPanel(p)
	case protocol.TypeProcActionResult:
		var p protocol.ProcActionResultPayload
		if err := env.Decode(&p); err != nil {
			return nil
		}
		if p.Message != "" {
			m.appendLine(p.Message)
		}
		return nil

	case protocol.TypeTaskQueued:
		var p protocol.TaskPayload
		if err := env.Decode(&p); err == nil {
			// 回执的 status 恒为 queued（服务端先落库再标记 running）。
			// 排队信息只进队列；运行中任务的显示不能被它抢占。
			at := time.Time{}
			if p.CreatedAt != 0 {
				at = time.UnixMilli(p.CreatedAt)
			}
			m.enqueueQueued(domain.TaskID(p.ID), p.Prompt, at)
			if m.runTaskID == "" {
				m.taskID, m.taskStatus = p.ID, p.Status
				m.syncCurrentTab()
			}
			m.appendLine(fmt.Sprintf("任务 %s 已提交，按会话内顺序执行（排队 %d）",
				shortID(p.ID), len(m.queue)))
		}
		return nil

	case protocol.TypeTaskCanceled:
		// 回执只表示「取消请求已被接受」：运行中的任务由服务端 agent 收尾，
		// 此刻可能仍是 running。终态以 task.status 事件为准，这里不能改本地状态。
		m.appendLine("已请求取消（等终态确认）")
		return nil

	case protocol.TypeError:
		var p protocol.ErrorPayload
		_ = env.Decode(&p)
		m.appendLine(fmt.Sprintf("错误 %s：%s", p.Code, p.Message))
		return nil

	case protocol.TypeEvent:
		return m.handleEvent(env)

	case protocol.TypeEventBatch:
		// 回放批量到货：一次 Update 应用整批，只重绘一次。逐帧重绘几百条历史
		// 就是用户看到的「恢复会话时刷屏」。
		var p protocol.EventBatchPayload
		if err := env.Decode(&p); err != nil {
			return nil
		}
		var cmds []tea.Cmd
		for _, item := range p.Events {
			one := protocol.Envelope{
				Type:      protocol.TypeEvent,
				SessionID: env.SessionID,
				Seq:       item.Seq,
			}
			if raw, err := json.Marshal(item); err == nil {
				one.Payload = raw
			}
			if cmd := m.handleEvent(one); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		if len(cmds) == 0 {
			return nil
		}
		return tea.Batch(cmds...)
	}
	return nil
}

// flushThought 把当前思考折成对话里的一行摘要并清空缓冲区。
//
// 全文仍然在事件日志里（assistant.thinking）；这里只保留「有过一段思考、
// 多少字」，避免多轮推理把对话撑满。
// 思考内容的显示状态：折叠成一行 / 限高窗口 / 全文。
const (
	// 顺序即 ctrl+t 的循环顺序：窗口 → 全文 → 折叠 → 窗口。
	// 零值必须是窗口：忘了初始化的地方也不该变成「只剩一行」。
	thoughtWindow = iota
	thoughtAll
	thoughtFolded
)

// thoughtWindowLines 是窗口态显示的行数：够看出思路，又不至于把回答顶出屏幕。
const thoughtWindowLines = 8

// appendThought 按当前状态渲染思考块。
//
// 窗口态固定显示前 8 行并注明总行数：思考通常前几行就交代了判断依据，
// 后面多是重复推演。想看全按 ctrl+t；想彻底不占地方再按一次折成一行。
func (m *Model) appendThought(emit func(string)) {
	if m.thought == "" {
		return
	}
	lines := strings.Split(m.thought, "\n")
	total := len(lines)
	s := m.styler
	switch m.thoughtMode {
	case thoughtFolded:
		emit(s.paint(styleMuted,
			fmt.Sprintf("⋯ 思考（%d 字，ctrl+t 展开）", len([]rune(m.thought)))))
		return
	case thoughtAll:
		if total > thoughtWindowLines {
			emit(s.paint(styleMuted, fmt.Sprintf("⋯ 思考（共 %d 行，ctrl+t 收起）", total)))
		}
	default: // thoughtWindow
		if total > thoughtWindowLines {
			emit(s.paint(styleMuted,
				fmt.Sprintf("⋯ 思考（共 %d 行，显示前 %d 行，ctrl+t 展开全部）", total, thoughtWindowLines)))
			lines = lines[:thoughtWindowLines]
		}
	}
	for i, part := range lines {
		if i == 0 {
			emit(s.paint(styleMuted, "⋯ "+part))
		} else {
			emit(s.paint(styleMuted, "  "+part))
		}
	}
}

func (m *Model) flushThought() {
	if m.thought == "" {
		return
	}
	round := ""
	if m.thoughtRound > 0 {
		round = fmt.Sprintf(" #%d", m.thoughtRound)
	}
	m.appendLine(fmt.Sprintf("⋯ 思考%s（%d 字）", round, len([]rune(m.thought))))
	m.thought = ""
	m.thoughtRound = 0
	m.thoughtFinal = false
	m.toolPending = nil
	m.clearActivity()
	m.thoughtMode = thoughtWindow
}

func (m *Model) handleEvent(env protocol.Envelope) tea.Cmd {
	// 后台标签的事件只更新徽标：它们与当前会话的对话区无关，混进对话框
	// 会让人以为两条会话的上下文是连着的。
	if env.SessionID != "" && env.SessionID != m.sessionID {
		return m.noteBackgroundEvent(env)
	}
	var p protocol.StreamEventPayload
	if err := env.Decode(&p); err != nil {
		return nil
	}
	if env.Seq == 0 && p.Kind == string(domain.EventAssistantThinkingDelta) {
		// 思考增量只走临时帧：拼在当前轮的思考块里。
		var delta domain.AssistantThinkingDeltaPayload
		if err := json.Unmarshal(p.Payload, &delta); err == nil {
			m.thought += delta.Text
		}
		return nil
	}
	if env.Seq == 0 && p.Kind == string(domain.EventAssistantDelta) {
		// 临时帧：只拼到当前流式段落，不进历史。正文一开始，思考就该收起来，
		// 否则一千字的推理会把正在生成的回答顶出屏幕。
		if m.thought != "" {
			m.thoughtFinal = true
		}
		var delta domain.AssistantDeltaPayload
		if err := json.Unmarshal(p.Payload, &delta); err == nil {
			if m.stream == "" {
				m.setActivity("正在输出")
			}
			m.stream += delta.Text
		}
		return nil
	}
	if env.Seq > 0 && env.Seq > m.lastSeq {
		m.lastSeq = env.Seq
	}
	// 运行中任务的事件才更新头部显示；排队任务的事件不能把 id 抢过去。
	if p.TaskID != "" && (m.runTaskID == "" || p.TaskID == m.runTaskID) {
		m.taskID = p.TaskID
	}
	if p.Kind == string(domain.EventApprovalRequested) {
		// 面板互斥：审批优先，否则用户会一边审 diff 一边管队列。
		m.queuePanel = nil
	}
	switch p.Kind {
	case string(domain.EventSessionCreated):
		// 同仓警告只在创建时出现：写路径有 CAS 保护，命令类工具则可能互踩。
		var s domain.SessionCreatedPayload
		if err := json.Unmarshal(p.Payload, &s); err == nil && len(s.SharedWorkspace) > 0 {
			m.appendLine(fmt.Sprintf("⚠ 同一仓库还有会话 %s 在运行（写入有 CAS 保护，命令可能互踩）",
				strings.Join(s.SharedWorkspace, ", ")))
		}
	case string(domain.EventSessionPrompted):
		// 附加提示可能来自别的客户端或全量重放：以事件为准，别只认回帧。
		var sp domain.SessionPromptedPayload
		if err := json.Unmarshal(p.Payload, &sp); err == nil {
			m.sessionPrompt = sp.Text
		}
	case string(domain.EventSessionRenamed):
		// 改名可能来自别的客户端（例如 jiaoag sessions rename）或全量重放：
		// 只认 sendCmd 的回帧会让状态栏停留在旧标题上。
		var r domain.SessionRenamedPayload
		if err := json.Unmarshal(p.Payload, &r); err == nil {
			m.sessionTitle = r.Title
			m.retitleSessionHeadline(r.Title)
			m.setTabTitle(m.sessionID, r.Title)
		}
	case string(domain.EventSessionUpdated):
		var s domain.SessionUpdatedPayload
		if err := json.Unmarshal(p.Payload, &s); err == nil {
			m.sessionProvider, m.sessionModel = s.Provider, s.Model
			printed := false
			if s.Mode != "" {
				// 模式切换也走 session.updated：回放时才不会只剩模型一句话。
				m.sessionMode = s.Mode
				m.setTabMode(m.sessionID, s.Mode)
				m.appendLine("模式已切换：" + modeLabel(s.Mode))
				printed = true
			}
			if s.Shared != nil {
				old := m.sessionShared
				m.sessionShared = *s.Shared
				m.setTabShare(m.sessionID, *s.Shared, m.sessionOwner)
				if old != *s.Shared {
					if *s.Shared {
						m.appendLine("会话已共享：同工作区成员只读可见（/unshare 撤回）")
					} else {
						m.appendLine("已取消共享")
					}
				}
				printed = true
			}
			if !printed {
				m.appendLine("模型已切换：" + modelLabel(s.Provider, s.Model))
			}
		}
	case string(domain.EventTaskQueued):
		// 提问的唯一来源：实时提交与全量重放都靠这条事件重建用户可见的对话行。
		var q domain.TaskQueuedPayload
		if err := json.Unmarshal(p.Payload, &q); err == nil {
			m.enqueueQueued(domain.TaskID(p.TaskID), strings.TrimSpace(q.Prompt), time.Now())
			if prompt := strings.TrimSpace(q.Prompt); prompt != "" {
				m.separateBlock()
				m.appendLine("› " + prompt)
			}
			if len(q.Skills) > 0 {
				m.appendLine("⋯ 加载技能：" + strings.Join(q.Skills, ", "))
			}
		}
	case string(domain.EventTaskStatus):
		var s domain.TaskStatusPayload
		if err := json.Unmarshal(p.Payload, &s); err == nil {
			tid := p.TaskID
			switch s.To {
			case domain.TaskRunning, domain.TaskWaitingApproval:
				// 只有真正在执行的才是 esc 的目标。
				if tid != "" {
					m.runTaskID = tid
					m.taskID = tid
					m.removeQueued(domain.TaskID(tid))
				}
				m.taskStatus = string(s.To)
				if m.taskStartedAt.IsZero() {
					m.taskStartedAt = time.Now()
				}
				if s.To == domain.TaskWaitingApproval {
					m.setActivity("等待审批")
				} else {
					m.setActivity("等待模型响应")
				}
				m.syncCurrentTab()
			case domain.TaskCompleted, domain.TaskFailed, domain.TaskCanceled:
				if tid != "" {
					m.removeQueued(domain.TaskID(tid))
				}
				// 排队任务被取消时，运行中任务的显示与流式文本不能被清掉。
				if tid == m.runTaskID || m.runTaskID == "" {
					m.taskStatus = string(s.To)
					m.stream = ""
					if tid != "" && tid == m.runTaskID {
						m.runTaskID = ""
					}
					// 终态也要回写标签：不然标签上的「●」会一直挂着，
					// 看上去像后台还在跑（状态栏已经显示已完成，两边对不上）。
					m.syncCurrentTab()
					m.clearActivity()
				}
			}
			if s.To == domain.TaskFailed && s.Error != "" {
				m.appendLine("失败：" + s.Error)
			}
			if s.PromptTok+s.OutputTok > 0 {
				m.tokens = s.PromptTok + s.OutputTok
			}

			// 终态补一行用量摘要：轮数、输入/输出 token、总耗时。状态栏只
			// 有合计 token，回答「这一趟花了多少、跑了多久」还得翻日志。
			if isTerminalStatus(string(s.To)) {
				// 累计 token 只在终态是"整趟的量"，这里折一次价；中途每个状态
				// 都加会把同一次用量重复计费。
				m.addTaskCost(s.PromptTok, s.OutputTok)
				m.addTaskUsage(m.turnModel, s.PromptTok, s.OutputTok)
				if tid == m.runTaskID || m.runTaskID == "" {
					m.appendLine(m.taskSummaryLine(s))
				}
			}
		}
		// 状态迁移（running → completed）这种机器语言只在中间态有用；
		// 终态已经有上面那行摘要，再来一行只是噪音。
		if line := describeEvent(p.Kind, p.Payload); line != "" && !isTerminalStatus(string(m.taskStatus)) {
			m.appendLine(line)
		}
	case string(domain.EventAssistantThinking):
		var t domain.AssistantThinkingPayload
		if err := json.Unmarshal(p.Payload, &t); err == nil {
			// 上一次思考还留在界面上：先折成一行摘要，避免多轮推理堆在一起。
			m.flushThought()
			m.thought = t.Text
			m.thoughtRound = t.Round
			m.thoughtFinal = true
		}
	case string(domain.EventAssistantStart):
		// 上下文超限重试会重新开始一轮流式，先把上一段半截文本与思考清掉。
		m.stream = ""
		m.flushThought()
		var start domain.AssistantStartPayload
		if err := json.Unmarshal(p.Payload, &start); err == nil {
			if start.ContextTokens > 0 {
				m.contextTokens = start.ContextTokens
			}
			if start.ContextBudget > 0 {
				m.contextBudget = start.ContextBudget
			}
			// 会话没显式指定模型时（跟随服务端默认），状态栏原本什么都不显示。
			// assistant.start 报的是这一轮真正用的模型，用它兜底——包括单次
			// 任务的模型覆盖，界面上看到的与请求里发出去的一致。
			if start.Model != "" {
				m.sessionModel = start.Model
			}
			m.turnModel = start.Model
			if m.turnModel == "" {
				m.turnModel = m.sessionModel
			}
			m.turnStartedAt = time.Now()
			if start.Model != "" {
				m.syncCurrentTab()
			}
		}
	case string(domain.EventRoundStarted):
		var r domain.RoundStartedPayload
		if err := json.Unmarshal(p.Payload, &r); err == nil {
			// 轮次分隔：第二轮机起才画，第一轮前面就是用户那句 prompt。
			// 多轮工具循环没有分隔时，历史看起来是一整块。
			if r.Round > 1 {
				m.separateBlock()
				// 轮次头顺带报上一轮的上下文占用：多轮任务里「还剩多少预算」
				// 比「第几轮」更影响判断，而它此刻已经能算出来。
				header := fmt.Sprintf("── 第 %d 轮 ──", r.Round)
				if m.contextTokens > 0 {
					header = fmt.Sprintf("── 第 %d 轮 · %s ──", r.Round,
						contextLabel(m.contextTokens, m.contextBudget))
				}
				m.appendLine(header)
			}
			m.round = r.Round
			m.setActivity("等待模型响应")
		}
	case string(domain.EventContextCompacted):
		var c domain.ContextCompactedPayload
		if err := json.Unmarshal(p.Payload, &c); err == nil {
			m.appendLine(fmt.Sprintf("⋯ 上下文已压缩：%d 条较早消息 → %d 字摘要", c.CoveredMessages, c.SummaryChars))
		}
	case string(domain.EventAssistantMessage):
		var a domain.AssistantMessagePayload
		if err := json.Unmarshal(p.Payload, &a); err == nil {
			m.stream = ""
			if a.Text != "" {
				m.separateBlock()
				m.appendLine("jiaoag: " + a.Text)
			}
			for _, call := range a.ToolCalls {
				m.startToolCall(call.ID, call.Name, call.Args)
			}
		}
	case string(domain.EventToolResult):
		var t domain.ToolResultPayload
		if err := json.Unmarshal(p.Payload, &t); err == nil {
			m.finishToolCall(t)
			m.setActivity("等待模型响应")
			// 技能正文是给模型的操作手册，逐行铺在对话里只会淹没上下文。
			if !(t.Tool == "skill" && !t.IsError) {
				m.appendOutputPreview(t)
			}
		}
	case string(domain.EventApprovalRequested):
		var a domain.ApprovalRequestedPayload
		if err := json.Unmarshal(p.Payload, &a); err == nil {
			m.setActivity("等待审批")
			m.showApprovalRequest(a, true)
		}
	case string(domain.EventApprovalResolved):
		var a domain.ApprovalResolvedPayload
		if err := json.Unmarshal(p.Payload, &a); err == nil {
			if m.approval != nil && m.approval.id == string(a.ApprovalID) {
				m.approval = nil
			}
			m.appendLine("— 审批 " + decisionLabel(a.Decision))
			m.setActivity("等待模型响应")
		}
	case string(domain.EventProposalApplied):
		var p2 domain.ProposalAppliedPayload
		if err := json.Unmarshal(p.Payload, &p2); err == nil {
			if p2.Auto {
				// 免审写入不是静默写入：谁在什么时候改了哪个文件，对话里也要留痕。
				m.appendLine("⋯ 自动应用（" + autoWriteScope(p2.Mode) + "）：" + p2.Path)
				break
			}
			m.appendLine("✔ 已写入 " + p2.Path)
		}
	case string(domain.EventProposalRejected):
		var p2 domain.ProposalRejectedPayload
		if err := json.Unmarshal(p.Payload, &p2); err == nil {
			m.appendLine(fmt.Sprintf("✖ 未写入 %s（%s）", p2.Path, p2.Status))
		}
	case string(domain.EventError):
		var e domain.ErrorPayload
		if err := json.Unmarshal(p.Payload, &e); err == nil {
			m.appendLine("错误：" + e.Message)
		}
	}
	return nil
}

// View 渲染状态行、对话与输入行。
// showApprovalRequest 把一个 approval.requested 载荷变成审批面板状态。
// 实时事件与重连快照共用；announce=false 时不重复写历史提示行。
func (m *Model) showApprovalRequest(a domain.ApprovalRequestedPayload, announce bool) {
	if a.Kind == domain.ApprovalCommand {
		m.approval = &approvalView{
			id:        string(a.ApprovalID),
			kind:      string(a.Kind),
			command:   a.Command,
			shell:     a.Shell,
			cwd:       a.Cwd,
			backend:   a.Backend,
			timeoutMS: a.TimeoutMS,
			reason:    a.Reason,
			scope:     a.Scope,
		}
		if announce {
			shown := strings.Join(a.Command, " ")
			if a.Shell != "" {
				shown = a.Shell
			}
			m.appendLine("⚠ 待审批命令：" + compact(shown))
		}
		return
	}
	if a.Kind == domain.ApprovalExternal {
		m.approval = &approvalView{
			id:     string(a.ApprovalID),
			kind:   string(a.Kind),
			tool:   a.Tool,
			source: a.Source,
			args:   a.Args,
			reason: a.Reason,
			scope:  a.Scope,
		}
		if announce {
			m.appendLine(fmt.Sprintf("⚠ 待审批外部工具：%s（%s）", a.Tool, a.Source))
		}
		return
	}
	added, removed := patch.Stats(a.Diff)
	view := &approvalView{
		id:        string(a.ApprovalID),
		path:      a.Path,
		diff:      a.Diff,
		truncated: a.Truncated,
		added:     added,
		removed:   removed,
		reason:    a.Reason,
		scope:     a.Scope,
	}
	// 只有一块时逐块选择没有意义，直接走全量视图。
	if hs, err := patch.ParseHunks(a.Diff); err == nil && len(hs) > 1 {
		view.hunks = hs
		view.hunkSel = make([]bool, len(hs))
		for i := range view.hunkSel {
			view.hunkSel[i] = true
		}
	}
	m.approval = view
	// 面板占屏，提示行要短：详情在下面几行。
	if announce {
		m.appendLine("⚠ 待审批：" + a.Path)
	}
}

// View 渲染一帧。
//
// 两栏：左栏是标签、对话、composer 与状态行；右栏（≥120 列）常驻 agent 自身
// 的信息——上下文占用、用量、队列、技能、MCP 连接。右栏一直在，所以审批时
// 也能看见「这次写入会不会影响上下文」。
//
// 硬约束：全屏时每帧行数恰等于终端高度。多一行 alt screen 就会积压滚动，
// 用户往上翻会看到旧帧、底部输入框被顶走。
func (m *Model) View() tea.View {
	width := m.width
	if width <= 0 {
		width = 100
	}
	height := m.height
	if height <= 0 {
		height = 30
	}

	// 面板先量高度：它决定内容区还能留几行。
	panelText, hasPanel := m.panelText()
	var panelLines []string
	if hasPanel {
		panelLines = strings.Split(strings.TrimRight(panelText, "\n"), "\n")
	}
	l := newLayout(width, height, m.inputVisualRows(width), len(panelLines))
	if !m.fullscreen {
		// 内联模式没有固定视口：右栏与裁剪都不成立，保留 scrollback。
		l.Side = 0
		l.Left = width
	}

	// 一、左栏各行。meta 与 out 逐行对应，只为了框选：非内容行不可选。
	left := make([]string, 0, height)
	meta := make([]viewLine, 0, height)
	fixed := func(n int) {
		for i := 0; i < n; i++ {
			meta = append(meta, viewLine{group: -1, abs: -1})
		}
	}
	left = append(left, m.tabLine(l.Left))
	fixed(1)

	// 内容区永远在：面板打开时它退到面板上方，仍留 panelMinContent 行，
	// 否则用户看不见自己在批哪一段。
	// 斜杠补全浮层贴在 composer 上方：它是底部浮层而不是面板——输入行仍可
	// 继续打字。面板打开时由面板自己占位，不再叠一层。
	var compRows []string
	if !hasPanel {
		compRows = m.renderCompletion(l.Left)
	}
	rows, rowsMeta := m.buildContentRows(l.Left)
	// 键盘选择的坐标空间是完整内容行：视口裁剪只影响渲染。
	m.contentRows = append([]viewLine(nil), rowsMeta...)
	m.contentHeight = len(rowsMeta)
	avail := l.Content() - len(compRows)
	if avail < 1 {
		avail = 1
	}
	rows, rowsMeta = m.windowContent(rows, rowsMeta, avail)
	// 内联模式没有固定视口：面板打开时若仍铺全部历史，面板会被推到屏幕外，
	// 所以这种情况下只画面板——用户打开它就是要看它。
	if m.fullscreen || !hasPanel {
		left = append(left, rows...)
		meta = append(meta, rowsMeta...)
	}
	for _, row := range compRows {
		left = append(left, padDisplay(truncateDisplay(row, l.Left), l.Left))
		fixed(1)
	}
	if hasPanel {
		panelLines = m.decoratePanel(panelLines, l.Left)
		left = append(left, fitPanel(panelLines, l.Panel)...)
		fixed(l.Panel)
		if l.Modal > 0 {
			left = append(left, "")
			fixed(1)
		}
	} else if l.Gap > 0 {
		left = append(left, "")
		fixed(1)
	}
	left = append(left, m.composerLines(l.Left, hasPanel)...)
	fixed(l.Composer)
	left = append(left, m.statusLine(l.Left))
	fixed(1)

	// 二、右栏：整高，窄屏为空。
	var side []string
	if l.Side > 0 {
		side = m.renderSidebar(l.Side-1, l.Height)
	}

	// 三、拼装。左栏补到 Left 宽，再一条竖线（背景着色的空格），再右栏。
	var out []string
	if !m.fullscreen {
		out = left
	} else {
		out = make([]string, 0, height)
		for i := 0; i < height; i++ {
			line := ""
			if i < len(left) {
				line = left[i]
			}
			line = padDisplay(truncateDisplay(line, l.Left), l.Left)
			if l.Side > 0 {
				line += m.styler.gutter(bgSurfaceAlt) + side[i]
				// 右栏同样可选中：策略指纹、MCP 名字、上下文数字都要能复制。
				if i < len(meta) {
					if text := strings.TrimRight(stripANSI(side[i]), " "); strings.TrimSpace(text) != "" {
						meta[i].side = text
						meta[i].sideOff = l.Left + 1
						meta[i].selectable = true
					}
				}
			}
			if displayWidth(line) > width {
				line = truncateDisplay(line, width)
			}
			out = append(out, line)
		}
	}

	// 四、框选高亮。坐标是屏幕列：内容行前面有前缀，先减掉 off 再切文字。
	if m.selectMode || m.sel.active {
		for i := 0; i < len(out) && i < len(meta); i++ {
			v := meta[i]
			if !v.selectable {
				continue
			}
			key := i
			if m.sel.absolute {
				key = v.abs
				if key < 0 {
					// 右栏行没有内容行号：键盘选择只覆盖对话正文。
					continue
				}
			}
			rowWidth := displayWidth(v.text) + v.off
			if v.side != "" {
				rowWidth = v.sideOff + displayWidth(v.side)
			}
			from, to, on := m.sel.span(key, rowWidth)
			left := v.lead + v.text
			if on {
				lf, lt := from-v.off, to-v.off
				if from < v.off {
					lf = 0
				}
				if lt >= 0 && lt >= lf {
					left = v.lead + highlightCells(v.text, lf, lt, m.styler.enabled)
				}
			}
			if v.side != "" {
				sideOut := v.side
				if on && to >= v.sideOff {
					sf := from - v.sideOff
					if sf < 0 {
						sf = 0
					}
					sideOut = highlightCells(v.side, sf, to-v.sideOff, m.styler.enabled)
				}
				left = padDisplay(left, l.Left) + m.styler.gutter(bgSurfaceAlt) + sideOut
			}
			out[i] = left
			if m.selectMode && !m.sel.active && v.abs == m.keyCursor.row {
				col := m.keyCursor.col - v.off
				out[i] = v.lead + highlightCells(v.text, col, col, m.styler.enabled)
			}
		}
	}
	m.viewRows = meta

	// 全屏帧末尾不能多一个换行：帧高会变成 height+1，终端随之滚一行。
	text := strings.Join(out, "\n")
	if !m.fullscreen {
		text += "\n"
	}
	view := tea.NewView(text)
	view.AltScreen = m.fullscreen
	if m.mouse && m.fullscreen {
		view.MouseMode = tea.MouseModeCellMotion
	}
	return view
}

// panelText 返回当前打开的面板文本（没有面板时 has 为 false）。
func (m *Model) panelText() (string, bool) {
	switch {
	case m.approval != nil && !m.approval.collapsed:
		return m.renderApprovalPanel(), true
	case m.queuePanel != nil:
		return m.renderQueuePanel(), true
	case m.modelPanel != nil:
		return m.renderModelPanel(), true
	case m.skillPanel != nil:
		return m.renderSkillPanel(), true
	case m.mcpPanel != nil:
		return m.renderMCPPanel(), true
	case m.usagePanel:
		return m.renderUsagePanel(), true
	case m.statusPanel != nil:
		return m.renderStatusPanel(), true
	case m.allowancePanel != nil:
		return m.renderAllowancePanel(), true
	case m.procsPanel != nil:
		return m.renderProcsPanel(), true
	case m.sessionsPanel != nil:
		return m.renderSessionsPanel(), true
	case m.help:
		return m.renderHelpPanel(), true
	}
	return "", false
}

// fitPanel 把面板文本裁/补到恰好 h 行。
//
// 面板自己声明的行数是"理想值"：小终端上必须让位给内容区，否则用户看不到
// 自己在批哪一段。被裁时补一行提示，而不是静默截断。
func fitPanel(lines []string, h int) []string {
	out := make([]string, 0, h)
	if len(lines) > h {
		keep := h
		if keep > 1 {
			keep = h - 1
		}
		out = append(out, lines[:keep]...)
		if h > 1 {
			out = append(out, "…（面板内容超出终端高度，调高窗口可看全）")
		}
	} else {
		out = append(out, lines...)
	}
	for len(out) < h {
		out = append(out, "")
	}
	return out
}

// decoratePanel 给面板套统一外观：标题强调、分隔线压暗并换成 ASCII、
// 底栏提示压暗，整块在左栏里居中。
//
// 各面板仍各自产文本——它们的内容形状差别太大（diff、会话列表、进程表），
// 强行抽成组件只会把差异藏进参数。但"看起来是同一个应用"靠的正是这四件事：
// 标题、分隔线、底栏、边距。
func (m *Model) decoratePanel(lines []string, left int) []string {
	if len(lines) == 0 {
		return lines
	}
	s := m.styler
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		plain := stripANSI(line)
		trimmed := strings.TrimSpace(plain)
		isRule := len([]rune(trimmed)) >= 8 &&
			strings.Trim(trimmed, "─-") == ""
		switch {
		case isRule:
			// 旧面板用 ─（U+2500）画分隔线：它在部分终端是双宽，整行会折行。
			// 只替换"整行都是分隔符"的行，正文里出现的 ─ 保持原样。
			line = s.paint(styleFaint, strings.Repeat("-", displayWidth(plain)))
		case i == 0:
			if !strings.Contains(line, "\x1b") {
				line = s.paint(styleAccent, line)
			}
		case i == len(lines)-1:
			if !strings.Contains(line, "\x1b") {
				line = s.paint(styleMuted, line)
			}
		}
		out = append(out, line)
	}
	// 居中：面板宽 72（panelWidth），左栏更宽时左右各留一半。
	margin := (left - panelWidth) / 2
	if margin <= 0 {
		return out
	}
	pad := strings.Repeat(" ", margin)
	for i := range out {
		out[i] = pad + out[i]
	}
	return out
}

// inputVisualRows 是输入区需要的行数（1..4）。composer 用它算高度，
// 所以必须与 composerLines 的折行方式完全一致。
func (m *Model) inputVisualRows(width int) int {
	if m.sessionID == "" || m.renamingSession != "" && m.input == "" {
		return composerInputMin
	}
	room := width - 4 // 左右竖线各 1 列，正文再留 2 列内边距
	if room < 8 {
		room = 8
	}
	rows := len(wrapStyled(m.input, room))
	return clampInt(rows, composerInputMin, composerInputMax)
}

// composerLines 渲染 composer：顶边、输入 1..4 行、框内底行。
//
// 框内底行同时承载模型信息与「此刻在干什么」——它们每秒都可能变，放在这里
// 才能一眼扫到；策略与预算这类"想查才看"的进 /status 与右栏。
func (m *Model) composerLines(width int, modal bool) []string {
	s := m.styler
	lines := make([]string, 0, composerInputMax+2)
	lines = append(lines, s.paint(styleFaint, strings.Repeat("-", width)))

	inner := width - 2
	if inner < 4 {
		inner = 4
	}
	text := m.input
	if modal {
		// 面板占住输入位置：这里给一句说明，而不是留一条看不懂的空白。
		text = "面板打开中，esc 返回"
	} else if m.readOnlyView() {
		text = "只读查看（共享会话）：不能提交任务或裁决审批"
	}
	rows := wrapStyled(text, inner-2)
	if len(rows) == 0 {
		rows = []string{""}
	}
	if len(rows) > composerInputMax {
		rows = rows[len(rows)-composerInputMax:]
	}
	for i, chunk := range rows {
		body := "  " + chunk
		if i == len(rows)-1 && !modal && m.sessionID != "" && !m.readOnlyView() {
			body += s.paint(styleAccent, "▏")
		}
		lines = append(lines, m.composerRow(body, width))
	}

	// 框内底行：左「模型 · 状态 · 动作」，右「键位提示」。
	left := make([]string, 0, 4)
	if chip := m.modeChip(); chip != "" {
		left = append(left, chip)
	}
	if m.sessionModel != "" {
		left = append(left, s.paint(styleStrong, m.sessionModel))
	}
	if m.sessionProvider != "" {
		left = append(left, s.paint(styleMuted, m.sessionProvider))
	}
	left = append(left, m.statusChip())
	if n := len(m.queue); n > 0 {
		left = append(left, s.paint(styleWarn, fmt.Sprintf("排队 %d", n)))
	}
	if m.forcedModel != "" {
		left = append(left, s.paint(styleWarn, "下一条 "+m.forcedModel))
	}
	if m.activity != "" {
		left = append(left, s.paint(styleMuted, fmt.Sprintf("⏱ %s %s", elapsedLabel(time.Since(m.activityAt)), m.activity)))
	}
	if m.notice != "" {
		kind := styleOK
		if m.noticeErr {
			kind = styleWarn
		}
		left = append(left, s.paint(kind, m.notice))
	}
	leftLine := strings.Join(left, s.paint(styleFaint, " · "))
	if displayWidth(leftLine) > inner {
		leftLine = truncateDisplay(leftLine, inner)
	}
	right := s.paint(styleFaint, m.fitHints(inner-displayWidth(leftLine)-2))
	lines = append(lines, m.composerRowWithRight(leftLine, right, width))
	return lines
}

// composerRow 给一行套上左右竖线。竖线是背景着色的空格，宽度恒为 1，
// 不会像 │/┃ 那样被某些终端当双宽。
func (m *Model) composerRow(body string, width int) string {
	s := m.styler
	inner := width - 2
	if inner < 1 {
		inner = 1
	}
	if displayWidth(body) > inner {
		body = truncateDisplay(body, inner)
	}
	return s.gutter(bgSurfaceAlt) + padDisplay(body, inner) + s.gutter(bgSurfaceAlt)
}

func (m *Model) composerRowWithRight(left, right string, width int) string {
	inner := width - 2
	if inner < 1 {
		inner = 1
	}
	gap := inner - displayWidth(left) - displayWidth(right)
	if gap < 1 {
		gap = 1
		right = ""
	}
	body := left + strings.Repeat(" ", gap) + right
	return m.composerRow(body, width)
}

// statusLine 是整帧最底一行：左「我在哪」，右「这个会话花了多少」。
//
// 刻意做薄：状态、动作、模型都在 composer 框内，这一行只回答定位与开销。
func (m *Model) statusLine(width int) string {
	s := m.styler
	// 连接状态必须留在这里：断线时输入框还亮着，只有这一个信号告诉用户
	// 发出去的东西还没人接。
	conn := s.paint(styleErr, "●") + " " + s.paint(styleMuted, "未连接")
	if m.conn != nil {
		conn = s.paint(styleOK, "●") + " " + s.paint(styleMuted, "已连接")
	}
	left := conn
	if m.user != "" {
		// 只有绑定了用户的令牌才显示身份：单用户旧令牌不摆一个假的「default」。
		left += s.paint(styleFaint, " · ") + s.paint(styleMuted, "@"+m.user)
	}
	if dir := m.abbrevWorkspace(); dir != "" {
		if br := m.gitBranch(); br != "" {
			dir += ":" + br
		}
		left += s.paint(styleFaint, " · ") + s.paint(styleMuted, dir)
	}
	var right []string
	if m.contextTokens > 0 {
		label := humanTokens(m.contextTokens)
		if m.contextBudget > 0 {
			label += fmt.Sprintf(" (%d%%)", m.contextTokens*100/m.contextBudget)
		}
		right = append(right, label)
	}
	if m.tokens > 0 {
		right = append(right, humanTokens(m.tokens)+" tok")
	}
	right = append(right, "ctrl+p 命令")
	rightLine := strings.Join(right, s.paint(styleFaint, " · "))
	if displayWidth(left)+displayWidth(rightLine)+2 > width {
		rightLine = ""
	}
	gap := width - displayWidth(left) - displayWidth(rightLine)
	if gap < 1 {
		gap = 1
	}
	line := left + strings.Repeat(" ", gap) + rightLine
	if displayWidth(line) > width {
		line = truncateDisplay(line, width)
	}
	return line
}

// gitBranch 只在第一次取用时读 .git/HEAD，之后复用：工作区分支在一次会话
// 里极少变，每帧读盘不值。
func (m *Model) gitBranch() string {
	if m.branchChecked {
		return m.branch
	}
	m.branchChecked = true
	m.branch = gitBranch(m.opts.Workspace)
	return m.branch
}

// tabLine 是顶部唯一一行：单会话画标题，多会话画标签。
func (m *Model) tabLine(width int) string {
	strip := m.renderTabStrip(width)
	if strip == "" {
		return ""
	}
	line := padDisplay(truncateDisplay(strip, width), width)
	return m.styler.band(line, bgSurfaceAlt, width)
}

// buildContentRows 把对话摊成视觉行，并记录每行的可复制信息。
//
// width 是左栏宽度：两栏布局下不再是整屏宽度，折行必须以左栏为准。
//
// 这里同时负责三件"渲染期才知道"的事：回合头（每条回复前一行元信息）、
// 代码块（围栏之后的几行换成偏暗底色）、以及去掉 role 前缀——`m.dialog`
// 里仍是纯文本，回放、日志、复制都不依赖这些装饰。
func (m *Model) buildContentRows(width int) ([]string, []viewLine) {
	rows := make([]string, 0, len(m.dialog)+1)
	meta := make([]viewLine, 0, len(m.dialog)+1)
	group := 0
	present := make(map[string]bool, len(m.toolGroups))
	for _, raw := range m.dialog {
		if gid, mark, _ := splitToolMark(raw); mark == 2 {
			present[gid] = true
		}
	}
	appendRow := func(styled, plain string, prompt, code bool) {
		for _, seg := range strings.Split(styled, "\n") {
			for _, row := range wrapStyled(seg, width) {
				lead := contentIndent
				out := lead + row
				switch {
				case prompt:
					// 用户消息整块铺底色：靠"面"区分角色，不靠前缀字符。
					out = m.styler.band(out, bgSurface, width)
				case code:
					out = m.styler.band(out, bgSurfaceAlt, width)
				}
				rows = append(rows, out)
				meta = append(meta, viewLine{
					text:       strings.TrimSuffix(stripANSI(row), "▏"),
					group:      group,
					abs:        len(meta),
					selectable: true,
					lead:       lead,
					off:        contentPadding,
				})
				group++
			}
		}
	}
	header := m.turnHeader()
	lastKind := ""
	codeFence := false
	codeLang := ""
	var codeLines []string
	// 代码块整体高亮：chroma 需要整段上下文（未闭合的字符串、缩进块），
	// 逐行分词会把跨行结构切碎。
	flushCode := func() {
		if len(codeLines) == 0 {
			return
		}
		hl := m.highlightBlock(codeLang, codeLines)
		for i, line := range codeLines {
			styled := paintStyle(stylePlain, line)
			if hl != nil && i < len(hl) {
				styled = hl[i]
			}
			appendRow(styled, line, false, true)
		}
		codeLines = nil
	}
	for _, raw := range m.dialog {
		gid, mark, line := splitToolMark(raw)
		if mark != 0 && !m.groupLineVisible(gid, mark, present) {
			continue
		}
		kind := blockKind(line)
		if kind == "assistant" && lastKind != "assistant" && header != "" {
			appendRow(header, "", false, false)
		}
		// 一条 dialog 条目里可能夹着换行（模型回答、工具输出）。围栏与代码行
		// 都必须按物理行处理：整段当成一行的话，语言名会连上正文，闭合围栏
		// 永远匹配不到。
		for i, seg := range strings.Split(line, "\n") {
			trimmed := strings.TrimSpace(seg)
			if strings.HasPrefix(trimmed, "```") {
				if !codeFence {
					codeLang = strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
					label := codeLang
					if label == "" {
						label = "代码"
					}
					appendRow(m.styler.paint(styleFaint, "  "+label), "  "+label, false, true)
				} else {
					flushCode()
				}
				codeFence = !codeFence
				continue
			}
			if codeFence {
				// 代码行不进 markdown：`#`、`**` 在代码里都是语义。
				codeLines = append(codeLines, seg)
				continue
			}
			text := seg
			if i == 0 {
				switch kind {
				case "prompt":
					// 用户消息靠底色成块，不再需要 "› " 前缀。
					text = strings.TrimPrefix(text, "› ")
				case "assistant":
					text = strings.TrimPrefix(text, "jiaoag: ")
				}
			}
			appendRow(m.styler.stylizeLine(text), text, kind == "prompt", false)
		}
		if kind != "" {
			lastKind = kind
		}
	}
	flushCode()
	m.appendThought(func(styled string) { appendRow(styled, "", false, false) })
	if m.stream != "" {
		if lastKind != "assistant" && header != "" {
			appendRow(header, "", false, false)
		}
		parts := strings.Split(m.stream, "\n")
		for i, part := range parts {
			line := part
			if i == len(parts)-1 && m.cancelable() {
				line += m.styler.paint(styleAccent, "▏")
			}
			appendRow(line, part, false, false)
		}
	}
	return rows, meta
}

// turnHeader 是一条回复前的元信息行：谁在答、用什么模型、跑了多久。
//
// 只回答「这条回答是怎么来的」；token、上下文在右栏与终态摘要里。
func (m *Model) turnHeader() string {
	s := m.styler
	parts := []string{s.paint(styleStrong, "jiaoag")}
	if m.turnModel != "" {
		parts = append(parts, s.paint(styleMuted, m.turnModel))
	} else if m.sessionModel != "" {
		parts = append(parts, s.paint(styleMuted, m.sessionModel))
	}
	if m.sessionProvider != "" {
		parts = append(parts, s.paint(styleMuted, m.sessionProvider))
	}
	if !m.turnStartedAt.IsZero() {
		parts = append(parts, s.paint(styleFaint, shortElapsed(time.Since(m.turnStartedAt))))
	}
	return strings.Join(parts, s.paint(styleFaint, " · "))
}

// windowContent 在全屏模式下按视口开窗，并保证恰好 avail 行。
//
// 按视觉行（而不是对话条目）开窗：一条历史里可能夹着换行，一条长行也可能
// 被折成三行，按条目算高度会低估，底部区就被推出屏幕。
func (m *Model) windowContent(rows []string, meta []viewLine, avail int) ([]string, []viewLine) {
	if !m.fullscreen {
		return rows, meta
	}
	if avail < 1 {
		avail = 1
	}
	// 选择模式的翻页粒度与窗口大小都以视口为准，不是整段内容长度。
	m.contentHeight = avail
	maxScroll := len(rows) - avail
	if maxScroll < 0 {
		maxScroll = 0
	}
	if m.scroll > maxScroll {
		m.scroll = maxScroll
	}
	end := len(rows) - m.scroll
	start := end - avail
	if start < 0 {
		start = 0
	}
	rows = append([]string(nil), rows[start:end]...)
	meta = append([]viewLine(nil), meta[start:end]...)
	if start > 0 {
		rows[0] = m.styler.paint(styleMuted, fmt.Sprintf("… 上方还有 %d 行（pgup/pgdn 翻）", start))
		meta[0] = viewLine{group: -1, abs: -1}
	}
	for len(rows) < avail {
		rows = append(rows, "")
		meta = append(meta, viewLine{group: -1, abs: -1})
	}
	return rows, meta
}

func (m *Model) statusChip() string {
	s := m.styler
	// 审批面板存在时状态就是「等裁决」：任务可能已被服务端标成
	// waiting_approval，但本地拿到事件之前也不该显示成运行中。
	if m.approval != nil {
		return s.paint(styleWarn, "[等待审批]")
	}
	switch m.taskStatus {
	case string(domain.TaskRunning):
		return s.paint(styleAccent, "[运行中]")
	case string(domain.TaskWaitingApproval):
		return s.paint(styleWarn, "[等待审批]")
	case string(domain.TaskQueued):
		return s.paint(styleWarn, "[排队中]")
	case string(domain.TaskCompleted):
		return s.paint(styleOK, "[已完成]")
	case string(domain.TaskFailed):
		return s.paint(styleErr, "[失败]")
	case string(domain.TaskCanceled):
		return s.paint(styleMuted, "[已取消]")
	}
	return s.paint(styleMuted, "[空闲]")
}

// fitHints 按项往给定宽度里塞键位提示：整项放不下就停，不切断某一项
// （半截的「enter 发」比没有更让人困惑）。
func (m *Model) fitHints(max int) string {
	if max <= 0 {
		return ""
	}
	sep := m.styler.paint(styleMuted, " · ")
	var kept []string
	for _, part := range m.hintParts(0) {
		candidate := part
		if len(kept) > 0 {
			candidate = strings.Join(kept, sep) + sep + part
		}
		if displayWidth(candidate) > max {
			break
		}
		kept = append(kept, part)
	}
	if len(kept) < 2 {
		return ""
	}
	return strings.Join(kept, sep)
}

// hintParts 是当前状态下的键位提示项，按重要性从高到低排列。
// 面板打开时显示面板的键，审批时显示裁决的键。
func (m *Model) hintParts(width int) []string {
	s := m.styler
	k := func(key, label string) string { return s.paint(styleAccent, key) + " " + label }

	var parts []string
	switch {
	case m.selectMode:
		parts = []string{k("hjkl/↑↓←→", "移动"), k("v", "起选"), k("y", "复制"), k("esc", "退出")}
	case m.approval != nil && m.approval.collapsed:
		parts = []string{k("esc", "展开待审批"), k("y/a/n", "直选"), k("?", "键位")}
	case m.approval != nil:
		if m.approval.selectMode {
			parts = []string{k("space", "勾选"), k("→←/jk", "换块"), k("y", "应用选中"), k("esc", "返回")}
		} else {
			parts = []string{k("tab", "切换按钮"), k("enter", "确认"), k("y/a/n", "直选"), k("v", "逐块")}
		}
	case m.queuePanel != nil:
		parts = []string{k("↑↓", "选择"), k("d", "取消任务"), k("esc", "关闭")}
	case m.modelPanel != nil:
		parts = []string{k("↑↓", "选择"), k("enter", "应用"), k("esc", "关闭")}
	case m.skillPanel != nil:
		parts = []string{k("↑↓", "选择"), k("enter", "指定"), k("x", "清除"), k("esc", "关闭")}
	case m.mcpPanel != nil:
		parts = []string{k("↑↓", "选择"), k("esc", "关闭")}
	case m.procsPanel != nil:
		parts = []string{k("↑↓", "选择"), k("s", "停止"), k("x", "终止孤儿"), k("d", "删记录"), k("r", "刷新"), k("esc", "关闭")}
	case m.sessionsPanel != nil:
		parts = []string{k("↑↓", "选择"), k("enter", "切换"), k("t", "改名"), k("d", "删除"), k("esc", "关闭")}
	case m.help:
		parts = []string{k("esc", "关闭")}
	case m.local != nil:
		parts = []string{k("ctrl+x", "终止本机命令"), k("?", "键位"), k("ctrl+c", "退出")}
	default:
		parts = []string{k("enter", "发送"), k("esc", "取消"), k("?", "键位"), k("ctrl+q", "队列")}
		if width >= 110 {
			parts = append(parts, k("ctrl+y", "选择复制"), k("↑↓", "历史"))
		}
		if width >= 90 {
			parts = append(parts, k("/models", "会话模型"), k("/model", "单次模型"), k("/skill", "技能"))
		}
	}
	return parts
}

// renderHelpPanel 是 ? 面板：版本、会话、完整键位、当前策略都收在这里，
// 不占常驻行。
func (m *Model) renderHelpPanel() string {
	s := m.styler
	var b strings.Builder
	b.WriteString(s.paint(styleAccent, "⌨ 键位与状态") + s.paint(styleMuted, fmt.Sprintf("  jiaoag %s", version.Version)) + "\n")
	b.WriteString(s.paint(styleMuted, strings.Repeat("─", panelWidth)) + "\n")
	rows := m.helpRows()
	info := []string{}
	if m.sessionID != "" {
		info = append(info, "会话 "+m.sessionID)
	}
	if m.opts.Workspace != "" {
		info = append(info, "工作区 "+m.opts.Workspace)
	}
	for _, r := range m.opts.Roots {
		info = append(info, "附加根 "+r.Alias+"="+r.Path)
	}
	// 面板本身不滚动：行数超过视口就从尾部截断并注明还剩几项，
	// 否则全屏裁剪会把标题和顶部几行键位吃掉（比缺几行更难读）。
	l := newLayout(m.width, m.height, composerInputMin, 0)
	// 面板替换内容区：标题、分隔线、底栏各占一行，其余都留给键位表。
	budget := l.Height - l.Rail - l.Composer - l.Status - 3
	if budget < 8 {
		budget = 8
	}
	if maxRows := budget - 3 - len(info); maxRows >= 3 && maxRows < len(rows) {
		dropped := len(rows) - maxRows
		rows = append(rows[:maxRows:maxRows], [2]string{"…", fmt.Sprintf("还有 %d 项，终端加高可看全", dropped)})
	}
	// 两列并排：键位与说明各占一列。单列时 30 多行放不进 24 行终端，
	// 后半截只能截断——偏偏被截掉的正是「有哪些命令」。
	colW := (panelWidth - 3) / 2
	cell := func(r [2]string) string {
		room := colW - 10
		if room < 6 {
			room = 6
		}
		return s.paint(styleAccent, padDisplay(r[0], 10)) + s.paint(stylePlain, truncateDisplay(r[1], room))
	}
	for i := 0; i < len(rows); i += 2 {
		line := padDisplay(cell(rows[i]), colW)
		if i+1 < len(rows) {
			line += " " + cell(rows[i+1])
		}
		b.WriteString(strings.TrimRight(line, " "))
		b.WriteByte('\n')
	}
	b.WriteString(s.paint(styleMuted, strings.Repeat("─", panelWidth)) + "\n")
	for _, line := range info {
		b.WriteString(s.paint(styleMuted, line) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// helpRows 返回 ? 面板的完整键位与命令列表。
//
// 单独抽出来是为了让测试能核对「斜杠命令都出现在帮助里」：面板展示时
// 会按终端高度截断，直接对渲染结果断言会随高度漂移。
func (m *Model) helpRows() [][2]string {
	return [][2]string{
		{"enter", "提交任务 / 确认面板动作"},
		{"↑ / ↓", "翻阅本机输入历史（第一次翻时保留当前草稿）"},
		{"esc", "取消运行中的任务 / 关闭面板 / 退出"},
		{"?", "打开或关闭这个面板"},
		{"ctrl+q", "队列面板"},
		{"ctrl+n / ctrl+p / ctrl+w", "会话标签：切换 / 关闭（至少保留一个）"},
		{"ctrl+r", "重连"},
		{"ctrl+o", "展开/收起最近一组工具活动（也可点汇总行）"},
		{"ctrl+t", "展开/折叠模型的思考内容"},
		{"ctrl+f", "切换全屏 / 内联（默认全屏，状态栏钉底）"},
		{"pgup/pgdn", "全屏下翻页"},
		{"ctrl+u/d", "全屏下半页翻"},
		{"home/end", "跳到最早 / 回到最新"},
		{"ctrl+x", "终止正在跑的 !本机命令"},
		{"/models /model", "切换会话模型 / 只给下一条任务指定模型"},
		{"/skill", "指定下一条任务加载的技能"},
		{"/技能名 问题", "用某个「仅手动」技能直接提交任务（不带问题则先指定）"},
		{"/mcp", "MCP server 与工具数"},
		{"/allow /ps", "本会话放行列表 / 后台进程（含孤儿），都能撤销、停止或删记录"},
		{"/status", "运行时自述：策略与后端、写入审批、预算、工具与技能来源"},
		{"/usage", "本会话用量：任务数、输入/输出 token、花费、按模型拆分"},
		{"/roots", "会话挂载的附加根"},
		{"/new", "新开一条会话（作为新标签，旧会话继续在后台跑）"},
		{"/sessions", "会话列表：切换、改名、删除"},
		{"/rename", "改当前会话标题（不带参数则填入输入行）"},
		{"/mode", "工作模式：plan 计划（只读）/ work 工作 / code 代码"},
		{"/share /unshare", "把当前会话只读共享给同工作区成员 / 撤回共享"},
		{"shift+tab", "循环切换工作模式"},
		{"/prompt", "设本会话的附加系统提示（不带参数看当前值，- 清空）"},
		{"/team-remember", "追加一条团队记忆（直接写入，带审计）"},
		{"/trust", "信任并加载项目级扩展（AGENTS.md / .jiaoag）"},
		{"/untrust", "撤销信任，不再加载项目级扩展"},
		{"!cmd", "在本机执行命令（不进模型、不审计）"},
		{"v", "审批时逐块选择"},
		{"tab", "审批时切换三个按钮"},
		{"拖选", "按住左键拖动框选，松开即复制到剪贴板"},
		{"ctrl+y", "键盘选择：hjkl/方向键移动，v 起选，y 复制整行或选区"},
		{"/exit", "退出（等同 ctrl+c）"},
		{"ctrl+c", "退出（有任务时确认一次）"},
	}
}

// abbrevWorkspace 把工作区路径缩成 ~/... 形式。状态栏宽度有限，
// 而仓库名在最右边——保留尾部比保留开头更有用。
// sessionHeadline 是对话里那条「你在哪条会话」的表头。
//
// 只有起了名字才带标题；没名字不塞会话 id——id 是给命令行和日志用的，
// 摆在对话第一行只会让人以为改名没生效。
func sessionHeadline(verb, title string) string {
	if strings.TrimSpace(title) == "" {
		return verb + "（未命名，/rename 可命名）"
	}
	return verb + "：" + title
}

// retitleSessionHeadline 把对话里的入口表头改成新标题。
//
// 它是表头而不是聊天内容：留着旧名字会让人以为改名没生效，所以就地改写。
func (m *Model) retitleSessionHeadline(title string) {
	for i := len(m.dialog) - 1; i >= 0; i-- {
		for _, verb := range []string{"已进入会话", "继续会话", "切换到会话"} {
			if strings.HasPrefix(m.dialog[i], verb) {
				m.dialog[i] = sessionHeadline(verb, title)
				return
			}
		}
	}
}

func (m *Model) abbrevWorkspace() string {
	path := m.opts.Workspace
	if path == "" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(path, home) {
		path = "~" + strings.TrimPrefix(path, home)
	}
	if displayWidth(path) <= 28 {
		return path
	}
	return truncateMiddle(path, 28)
}

// humanTokens 把 token 数缩成 1.2k 形式：状态栏只需要量级，精确值在审计里。
func humanTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%d", n)
}

// humanBudget 是预算分母的写法：整数 k/M，不要 32.0k 这种零点几位的噪音——
// 预算是个设置值，精确到千位就够，精度留给分子。
// contextLabel 是这一轮发出去的上下文占用（估算值）。
//
// 分母是配置里的预算（`agent.context_budget_tokens`），不是供应商的窗口大小：
// 两者可能不同，所以不写成「/32k window」以免误解。
func contextLabel(tokens, budget int) string {
	text := "ctx " + humanTokens(tokens)
	if budget > 0 {
		text += "/" + humanBudget(budget)
	}
	return text
}

func humanBudget(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.0fM", float64(n)/1_000_000)
	case n >= 1000:
		return fmt.Sprintf("%.0fk", float64(n)/1000)
	}
	return fmt.Sprintf("%d", n)
}

// truncateMiddle 保留首尾、砍中间：路径里最重要的是开头（~ 还是绝对路径）
// 与结尾（仓库名）。
func truncateMiddle(s string, width int) string {
	if displayWidth(s) <= width || width < 8 {
		return truncateDisplay(s, width)
	}
	left := width / 2
	right := width - left - 1
	return headDisplay(s, left) + "…" + tailDisplay(s, right)
}

// headDisplay 按显示宽度取头部（不加省略号）。
func headDisplay(s string, width int) string {
	var b strings.Builder
	used := 0
	for _, r := range s {
		w := runeWidth(r)
		if used+w > width {
			break
		}
		b.WriteRune(r)
		used += w
	}
	return b.String()
}

// tailDisplay 按显示宽度取尾部。
func tailDisplay(s string, width int) string {
	if width <= 0 {
		return ""
	}
	runes := []rune(s)
	used := 0
	i := len(runes)
	for i > 0 {
		w := runeWidth(runes[i-1])
		if used+w > width {
			break
		}
		used += w
		i--
	}
	return string(runes[i:])
}

// resetView 清空本地会话视图，只保留 sessionID。
//
// 全量重放前先清空：历史、流式文本残余、待审批面板都从事件与快照重建。
func (m *Model) resetView() {
	m.taskID, m.taskStatus, m.stream = "", "", ""
	m.thought, m.thoughtRound, m.thoughtFinal, m.thoughtMode = "", 0, false, thoughtWindow
	m.lastSeq = 0
	m.runTaskID = ""
	m.queue = nil
	m.queuePanel = nil
	m.modelPanel = nil
	m.skillPanel = nil
	m.mcpPanel = nil
	m.procsPanel = nil
	m.statusPanel = nil
	m.usagePanel = false
	m.usageTasks, m.usagePrompt, m.usageOutput = 0, 0, 0
	m.usageByModel = nil
	m.sessionsPanel = nil
	m.round, m.tokens = 0, 0
	m.costUSD, m.costKnown = 0, false
	m.contextTokens, m.contextBudget = 0, 0
	m.localLines, m.localOmitted = 0, 0
	m.completionSel, m.completionHidden = 0, false
	m.dialog = nil
	m.toolGroupReset()
	m.approval = nil
	// 选区绑定的是上一帧的屏幕行，换会话后必须作废，否则坐标会指向别的文字。
	m.sel = selectionState{}
	m.selectMode = false
	m.keyCursor = cursor{}
	m.contentRows = nil
	m.contentHeight = 0
	m.viewRows = nil
	m.notice = ""
}

// cancelable 报告本地是否认为有任务未结束（含排队）。esc 不依赖它：
// 取消只作用于 runTaskID，避免误取消排队任务。
func (m *Model) cancelable() bool {
	return m.taskStatus == string(domain.TaskQueued) || m.taskStatus == string(domain.TaskRunning)
}

// handleApprovalKey 处理审批面板上的按键。
//
// 面板打开时刻意不给输入行留任何按键：用户此刻要判断「这份改动对不对」，
// 误把 y/n 打进对话框会很危险。esc 也不退出——按错一次就丢掉整个会话
// 太贵了，要退出请用 ctrl+c。
func (m *Model) handleApprovalKey(key string) (tea.Model, tea.Cmd) {
	// 共享会话只读：看得到审批内容，但只有所有者能裁决（服务端同样会拒）。
	if m.readOnlyView() {
		switch key {
		case "y", "a", "n", "enter", "v", "tab", "shift+tab":
			m.appendLine("⚠ 只读查看：审批只能由会话所有者裁决")
			return m, nil
		}
	}
	v := m.approval
	if v.selectMode {
		return m.handleHunkKey(key)
	}
	total := len(strings.Split(strings.TrimRight(v.diff, "\n"), "\n"))
	switch key {
	case "esc":
		// 收起而非关闭：审批还在，只是让出屏幕；再按 esc 展开。
		v.collapsed = !v.collapsed
	case "tab", "right", "l":
		v.focus = (v.focus + 1) % 3
	case "shift+tab", "left", "h":
		v.focus = (v.focus + 2) % 3
	case "enter":
		return m.resolveApproval(approvalDecision(v.focus))
	case "v":
		// 逐块审批：只对多块 diff 开放，单块时全量面板已经够清楚。
		if len(v.hunks) > 1 {
			v.selectMode = true
			v.hunkCursor = 0
		}
	case "y":
		return m.resolveApproval(domain.DecisionAllowOnce)
	case "a":
		// 没有同类范围时「本会话内都批准」其实只覆盖这一条：shell 命令、
		// 敏感路径、发布类子命令都是这样。说清楚，并给出能真正省事的写法。
		if v.scope == "" {
			m.appendLine("⋯ 这条没有「同类」范围，只放行这一次；shell 命令每次都需确认。" +
				"需要反复执行请让模型用 argv + cwd，而不是 shell 里的 cd")
		}
		return m.resolveApproval(domain.DecisionAllowSession)
	case "n":
		return m.resolveApproval(domain.DecisionDeny)
	case "ctrl+r":
		// 断线时面板会一直挂着；不在这儿接住 ctrl+r，用户只剩 ctrl+c 一条路。
		// 重连会建一个新会话，connectedMsg 里会把面板清掉。
		m.approval = nil
		m.close()
		m.status = "重连中…"
		return m, m.connectCmd()
	case "up":
		if v.offset > 0 {
			v.offset--
		}
	case "down":
		if v.offset < total-1 {
			v.offset++
		}
	case "pgup":
		v.offset -= m.diffRows() - 2
		if v.offset < 0 {
			v.offset = 0
		}
	case "pgdown":
		v.offset += m.diffRows() - 2
		if v.offset > total-1 {
			v.offset = total - 1
		}
	}
	return m, nil
}

func (m *Model) resolveApproval(d domain.Decision) (tea.Model, tea.Cmd) {
	v := m.approval
	if v == nil || m.conn == nil {
		return m, nil
	}
	// 先清面板：裁决请求晚到或失败时，界面不该继续显示「待审批」。
	m.approval = nil
	m.appendLine("→ " + decisionLabel(d) + "（等待服务端确认）")
	payload := m.approvalResolvePayload(v, d)
	if len(payload.Hunks) > 0 && d == domain.DecisionAllowOnce {
		m.appendLine(fmt.Sprintf("⋯ 只应用第 %s 块，其余块保持原内容", joinHunkNumbers(payload.Hunks)))
	}
	return m, sendCmd(m.conn, protocol.TypeApprovalResolve, payload)
}

// approvalResolvePayload 把面板状态翻成裁决帧。抽出来是为了能在没有连接时断言
// 「部分块」到底发了什么——resolveApproval 本身依赖真实连接。
func (m *Model) approvalResolvePayload(v *approvalView, d domain.Decision) protocol.ApprovalResolvePayload {
	payload := protocol.ApprovalResolvePayload{
		SessionID:  m.sessionID,
		ApprovalID: v.id,
		Decision:   string(d),
	}
	if hunks := partialHunks(v); len(hunks) > 0 {
		payload.Hunks = hunks
	}
	return payload
}

// renderDiff 取出 diff 的 [offset, offset+height) 行，并报告后面还有没有内容。
//
// 纯函数：审批面板的翻页边界可以在没有终端的测试里断言。
func renderDiff(diff string, offset, height int) (lines []string, hasMore bool) {
	all := strings.Split(strings.TrimRight(diff, "\n"), "\n")
	if height <= 0 {
		height = diffPanelHeight
	}
	if offset < 0 {
		offset = 0
	}
	if offset > len(all) {
		offset = len(all)
	}
	end := offset + height
	if end > len(all) {
		end = len(all)
	}
	return all[offset:end], end < len(all)
}

// renderPanelHint 把一行键位提示按面板宽度折行输出（带换行）。
//
// 提示里混了中文与 ASCII：必须按显示宽度折，不能按 rune 数。
func (m *Model) renderPanelHint(text string) string {
	var b strings.Builder
	for i, line := range wrapDisplay(text, panelWidth) {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(m.styler.paint(styleMuted, line))
	}
	return b.String()
}

// diffRows 是审批面板一次展示多少行 diff：默认 18，终端矮时跟着缩，
// 否则卡片会顶掉输入行与状态栏。
func (m *Model) diffRows() int {
	h := m.height
	if h <= 0 {
		return diffPanelHeight
	}
	rows := h - 14
	if rows < 6 {
		rows = 6
	}
	if rows > diffPanelHeight {
		rows = diffPanelHeight
	}
	return rows
}

// approvalDecision 把按钮焦点翻成裁决。抽成纯函数是为了让「第几个按钮」
// 与「发什么决定」的映射能被直接测试，而不必真的连上服务端。
func approvalDecision(focus int) domain.Decision {
	switch focus {
	case 1:
		return domain.DecisionAllowSession
	case 2:
		return domain.DecisionDeny
	}
	return domain.DecisionAllowOnce
}

// renderApprovalButtons 画出三个按钮，焦点用 ▸ ◂ 包住。
//
// 为什么不是单选高亮块：终端里背景色不可靠（配色方案、无背景终端、屏幕
// 阅读器），用可见的括选符号能把焦点表达在所有降级环境里。y/a/n 直选仍然
// 有效，所以按钮上保留字母，老习惯不用改。
func (m *Model) renderApprovalButtons(v *approvalView) string {
	s := m.styler
	if m.readOnlyView() {
		return s.paint(styleMuted, "只读查看（共享会话）：审批只能由所有者裁决")
	}
	buttons := []struct {
		label string
		kind  style
	}{
		{"[y] 批准一次", styleAccent},
		{"[a] " + allowSessionLabel(v.scope), styleAccent},
		{"[n] 拒绝", styleErr},
	}
	parts := make([]string, 0, len(buttons))
	for i, btn := range buttons {
		if i == v.focus {
			parts = append(parts, s.paint(styleStrong, "▸")+s.paint(btn.kind, btn.label)+s.paint(styleStrong, "◂"))
			continue
		}
		parts = append(parts, s.paint(styleMuted, btn.label))
	}
	return strings.Join(parts, "   ")
}

// allowSessionLabel 把 a 键的真实覆盖范围写进按钮。
//
// 「本会话内都批准」在放宽之前是准确的（只覆盖同一组参数），现在会按目录或
// 子命令扩散，必须让按钮自己说清范围，否则用户以为只批了这一条。
func allowSessionLabel(scope string) string {
	if scope == "" {
		return "本会话内仅此一条"
	}
	return "本会话内" + scope + "同类都批准"
}

// renderApprovalPanel 按审批类型渲染 diff 面板或命令面板。
func (m *Model) renderApprovalPanel() string {
	v := m.approval
	if v.kind == string(domain.ApprovalCommand) {
		return m.renderCommandPanel()
	}
	if v.kind == string(domain.ApprovalExternal) {
		return m.renderExternalPanel()
	}
	if v.selectMode {
		return m.renderHunkSelectPanel()
	}
	s := m.styler
	var b strings.Builder
	// 截断时 +N −M 只是前 256 KB 的统计，必须写在脸上。
	suffix := ""
	if v.truncated {
		suffix = "，已截断"
	}
	fmt.Fprintf(&b, "%s %s%s\n", s.paint(styleWarn, "✎ 待审批"), s.paint(styleStrong, v.path),
		s.paint(styleMuted, fmt.Sprintf("（+%d −%d%s）", v.added, v.removed, suffix)))
	b.WriteString(strings.Repeat("─", 72))
	b.WriteByte('\n')

	lines, hasMore := renderDiff(v.diff, v.offset, m.diffRows())
	for _, line := range lines {
		b.WriteString(s.stylizeDiffLine(line))
		b.WriteByte('\n')
	}
	if hasMore {
		b.WriteString("… 还有更多（↓ / pgdn）\n")
	}
	if v.truncated {
		b.WriteString("[diff 过长已截断，批准前请先用编辑器核对]\n")
	}
	b.WriteString(s.paint(styleMuted, strings.Repeat("─", panelWidth)))
	b.WriteByte('\n')
	b.WriteString(m.renderApprovalButtons(v))
	b.WriteByte('\n')
	hint := "tab 切换 · enter 执行 · esc 收起 · ↑↓ 翻行 · [ctrl+r] 重连"
	if len(v.hunks) > 1 {
		hint += " · [v] 逐块"
	}
	b.WriteString(m.renderPanelHint(hint))
	return b.String()
}

// renderCommandPanel 逐 token 展示 argv，并写明 cwd / 后端 / 超时：用户批的
// 必须是「实际要跑的东西」，而不是一句「要不要执行命令」。
func (m *Model) renderCommandPanel() string {
	v := m.approval
	s := m.styler
	var b strings.Builder
	b.WriteString(s.paint(styleWarn, "⌘ 待审批命令") + "\n")
	b.WriteString(strings.Repeat("─", panelWidth))
	b.WriteByte('\n')
	// 长 token（上限 4 KB）必须折行：审批面板是用户判断「这串到底是什么」的
	// 唯一依据，一行冲出去看不见的部分等于没展示。
	if v.shell != "" {
		// shell 命令是一条整体：拆成 argv[0..2] 只会把真正要读的那段推到
		// 第三行，还会显示成 sh -c 这种与意图无关的形态。
		prefix := "  shell   "
		width := panelWidth - len(prefix)
		if width < 8 {
			width = 8
		}
		chunks := wrapText(v.shell, width)
		b.WriteString(prefix + chunks[0] + "\n")
		indent := strings.Repeat(" ", len(prefix))
		for _, chunk := range chunks[1:] {
			b.WriteString(indent + chunk + "\n")
		}
	} else {
		for i, token := range v.command {
			prefix := fmt.Sprintf("  argv[%d]  ", i)
			width := panelWidth - len(prefix)
			if width < 8 {
				width = 8
			}
			chunks := wrapText(token, width)
			b.WriteString(prefix + chunks[0] + "\n")
			indent := strings.Repeat(" ", len(prefix))
			for _, chunk := range chunks[1:] {
				b.WriteString(indent + chunk + "\n")
			}
		}
	}
	fmt.Fprintf(&b, "  cwd       %s\n", wrapOne(orDash(v.cwd), panelWidth-12))
	fmt.Fprintf(&b, "  backend   %s\n", orDash(v.backend))
	if v.timeoutMS > 0 {
		fmt.Fprintf(&b, "  timeout   %s\n", (time.Duration(v.timeoutMS) * time.Millisecond).String())
	}
	if v.reason != "" {
		fmt.Fprintf(&b, "  判定      %s\n", v.reason)
	}
	b.WriteString(s.paint(styleMuted, strings.Repeat("─", panelWidth)))
	b.WriteByte('\n')
	b.WriteString(m.renderApprovalButtons(v))
	b.WriteByte('\n')
	b.WriteString(m.renderPanelHint("tab 切换 · enter 执行 · esc 收起 · [ctrl+r] 重连 · ctrl+c 退出"))
	return b.String()
}

// renderExternalPanel 展示一次外部工具调用。用户看不到 argv/diff，能判断的
// 只有「哪个来源的哪个工具、要带什么参数」——这三项必须完整可读。
func (m *Model) renderExternalPanel() string {
	v := m.approval
	s := m.styler
	var b strings.Builder
	b.WriteString(s.paint(styleWarn, "⇄ 待审批外部工具") + "\n")
	b.WriteString(strings.Repeat("─", panelWidth))
	b.WriteByte('\n')
	fmt.Fprintf(&b, "  tool      %s\n", orDash(v.tool))
	fmt.Fprintf(&b, "  source    %s\n", orDash(v.source))
	if v.args != "" {
		chunks := wrapText(v.args, panelWidth-12)
		b.WriteString("  args      " + chunks[0] + "\n")
		for _, chunk := range chunks[1:] {
			b.WriteString("            " + chunk + "\n")
		}
	}
	if v.reason != "" {
		fmt.Fprintf(&b, "  判定      %s\n", wrapOne(v.reason, panelWidth-12))
	}
	b.WriteString(s.paint(styleMuted, strings.Repeat("─", panelWidth)))
	b.WriteByte('\n')
	b.WriteString(m.renderApprovalButtons(v))
	b.WriteByte('\n')
	b.WriteString(s.paint(styleMuted, "tab 切换焦点 · enter 执行 · esc 收起（不裁决） · ctrl+c 退出"))
	return b.String()
}

// autoWriteScope 把免审写入的放行依据翻成人话。
func autoWriteScope(mode string) string {
	switch mode {
	case "tmp":
		return "临时目录内"
	case "workspace":
		return "工作区内"
	default:
		return "按配置免审"
	}
}

func decisionLabel(d domain.Decision) string {
	switch d {
	case domain.DecisionAllowOnce:
		return "已批准（一次）"
	case domain.DecisionAllowSession:
		return "已批准（本会话内同类请求）"
	case domain.DecisionDeny:
		return "已拒绝"
	case domain.DecisionExpired:
		return "已过期"
	default:
		return string(d)
	}
}

// wrapText 按显示宽度（rune 数）折行，不切断多字节字符。
func wrapText(s string, width int) []string {
	if s == "" {
		return []string{""}
	}
	if width <= 0 {
		return []string{s}
	}
	runes := []rune(s)
	out := make([]string, 0, len(runes)/width+1)
	for len(runes) > width {
		out = append(out, string(runes[:width]))
		runes = runes[width:]
	}
	return append(out, string(runes))
}

// wrapOne 把单行字段的首行折出来：面板其余部分靠 wrapText，这里只用于
// cwd 这类可能很长的单值字段。
func wrapOne(s string, width int) string {
	chunks := wrapText(s, width)
	if len(chunks) == 1 {
		return chunks[0]
	}
	return chunks[0] + "…"
}

// outputPreview 把命令输出折成界面上的几行。
//
// 摘要行只有退出码与耗时；「超时被终止」和编译/测试的失败诊断都只写在正文里。
// 不预览正文时，用户看到的就是一句「出错 · 退出码 1」，等于什么都没说。
// outputFold 是一条被折叠的命令输出：折叠后的那一行文字，以及展开时要
// 插回对话区的行。
type outputFold struct {
	collapsed string
	expanded  string
	lines     []string
}

// maxExpandedLines 限制一次展开插回多少行。全文本来就在输出日志里，界面上
// 展开是为了当场看清，不是替代日志查看器。
const maxExpandedLines = 200

// appendOutputPreview 把命令输出写进对话区。
//
// 超过 maxOutputPreviewLines 时只留前几行，后面折成一行可点击的提示：鼠标
// 点它就地展开，再点收起。折起来的内容保存在 m.folds，不进事件日志——它只是
// 这一帧的显示状态，回放时会由同一条 tool.result 重新生成。
func (m *Model) appendOutputPreview(t domain.ToolResultPayload) {
	if t.ExitCode == nil || strings.TrimSpace(t.Output) == "" {
		return
	}
	width := panelWidth - len([]rune(outputIndent))
	raw := strings.Split(strings.TrimRight(t.Output, "\n"), "\n")

	var shown, rest []string
	for _, line := range raw {
		chunks := wrapText(line, width)
		for _, chunk := range chunks {
			if len(shown) < maxOutputPreviewLines {
				shown = append(shown, outputIndent+chunk)
				continue
			}
			rest = append(rest, outputIndent+chunk)
		}
	}
	for _, line := range shown {
		m.appendLine(line)
	}
	if len(rest) == 0 {
		return
	}
	total := len(rest)
	if len(rest) > maxExpandedLines {
		rest = append(rest[:maxExpandedLines:maxExpandedLines],
			outputIndent+fmt.Sprintf("…（其余 %d 行见输出日志）", total-maxExpandedLines))
	}
	hint := outputTailHint(t)
	fold := &outputFold{
		collapsed: outputIndent + fmt.Sprintf("…（还有 %d 行，点击展开%s）", total, hint),
		expanded:  outputIndent + fmt.Sprintf("…（已展开 %d 行，点击收起）", total),
		lines:     rest,
	}
	m.folds = append(m.folds, fold)
	m.appendLine(fold.collapsed)
}

// toggleFoldAt 在点中折叠行时展开/收起它。返回 false 表示这一行不是折叠行。
func (m *Model) toggleFoldAt(dialogIndex int) bool {
	if dialogIndex < 0 || dialogIndex >= len(m.dialog) {
		return false
	}
	line := m.dialog[dialogIndex]
	for _, f := range m.folds {
		if line == f.collapsed {
			m.expandFold(dialogIndex, f)
			return true
		}
		if line == f.expanded {
			m.collapseFold(dialogIndex, f)
			return true
		}
	}
	return false
}

func (m *Model) expandFold(index int, f *outputFold) {
	insert := make([]string, 0, len(m.dialog)+len(f.lines))
	insert = append(insert, m.dialog[:index+1]...)
	insert = append(insert, f.lines...)
	insert = append(insert, m.dialog[index+1:]...)
	m.dialog = insert
	m.dialog[index] = f.expanded
	m.trimDialog()
}

func (m *Model) collapseFold(index int, f *outputFold) {
	end := index + 1 + len(f.lines)
	if end > len(m.dialog) {
		end = len(m.dialog)
	}
	kept := make([]string, 0, len(m.dialog))
	kept = append(kept, m.dialog[:index]...)
	kept = append(kept, m.dialog[end:]...)
	m.dialog = kept
	if index < len(m.dialog) {
		m.dialog[index] = f.collapsed
	} else {
		m.dialog = append(m.dialog, f.collapsed)
	}
}

// trimDialog 把对话裁回 maxLines，与 appendLine 的裁头规则一致。
func (m *Model) trimDialog() {
	if len(m.dialog) <= m.maxLines {
		return
	}
	drop := len(m.dialog) - m.maxLines
	m.dialog = append([]string(nil), m.dialog[drop:]...)
}

// dialogIndexAt 把内容区的视觉行号换算成对话条目下标。
//
// 内容区先铺对话、再铺思考与流式文本：落在后两者上的点击一律返回 -1。
func (m *Model) dialogIndexAt(abs int) int {
	if abs < 0 {
		return -1
	}
	width := m.width
	if width <= 0 {
		width = 100
	}
	row := 0
	for i, line := range m.dialog {
		for _, seg := range strings.Split(line, "\n") {
			n := len(wrapStyled(seg, width))
			if n == 0 {
				n = 1
			}
			if abs < row+n {
				return i
			}
			row += n
		}
	}
	return -1
}

func outputTailHint(t domain.ToolResultPayload) string {
	if t.OutputPath != "" {
		return "，全文见输出日志"
	}
	return ""
}

func (m *Model) close() {
	if m.local != nil {
		// 退出客户端不该把 !命令 的进程组留在后台。
		m.local.Stop()
		m.local = nil
	}
	if m.conn != nil {
		_ = m.conn.Close()
		m.conn = nil
	}
}

// requestQuit 处理退出：有活儿在跑就先问一次，第二次才真的退。
//
// 「有活儿」包括执行中/等待审批的任务、队列里的任务、以及本机 !命令。
// 内嵌模式下这句确认是唯一的刹车：退出会关掉运行时并取消这些任务。
func (m *Model) requestQuit() (tea.Model, tea.Cmd) {
	if m.busy() && !m.quitArmed {
		m.quitArmed = true
		m.appendLine("⚠ 还有任务在执行：再按一次 ctrl+c 退出，会取消任务并停止后台进程")
		return m, nil
	}
	m.quitting = true
	m.close()
	return m, tea.Quit
}

func (m *Model) busy() bool {
	if m.runTaskID != "" || m.local != nil || len(m.queue) > 0 {
		return true
	}
	switch m.taskStatus {
	case string(domain.TaskRunning), string(domain.TaskWaitingApproval), string(domain.TaskQueued):
		return true
	}
	return false
}

// separateBlock 在开始新的一段（用户提问 / 模型回复 / 新一轮）之前空一行。
//
// 工具调用与结果已经合并成单行（见 activity.go），连续几轮下来对话会挤成一
// 整块，很难看出「上一段结论到哪儿结束、下一段从哪儿开始」。空行是最省地
// 的边界：不占横向宽度，也不需要额外的颜色或符号。
//
// 末尾已经是空行或刚画过轮次分隔线时不再插入——分隔线本身就是边界，紧跟
// 一行空行反而把「第 N 轮」和它下面的回复拆开。
func (m *Model) separateBlock() {
	if len(m.dialog) == 0 {
		return
	}
	last := m.dialog[len(m.dialog)-1]
	if last == "" || strings.HasPrefix(last, "── ") {
		return
	}
	m.appendLine("")
}

func (m *Model) appendLine(line string) {
	// 用户正在往上翻时不能把视图拽回底部：scroll 跟着内容一起加，
	// 看到的还是原来那几行，只把「下面又来了几行」记进 unseen。
	// 停在底部（scroll==0）时自然继续跟尾。
	if m.scroll > 0 {
		m.scroll++
		m.unseen++
	}
	m.dialog = append(m.dialog, line)
	// 只有分组自己的行能延续分组：模型插话、用户提问、轮次分隔线、输出预览
	// 都是断点，下一批工具调用另起一行汇总。
	if _, kind, _ := splitToolMark(line); kind == 0 {
		m.toolGroupActive = nil
	}
	if len(m.dialog) > m.maxLines {
		drop := len(m.dialog) - m.maxLines
		m.dialog = m.dialog[drop:]
		// 待合并的工具行跟着前移；已经被裁掉的就忘掉，结果回来时另起一行。
		for id, p := range m.toolPending {
			if p.index -= drop; p.index < 0 {
				delete(m.toolPending, id)
			}
		}
	}
}

// describeEvent 只给关心的事件生成一行摘要，其余事件不打扰界面。
func describeEvent(kind string, payload json.RawMessage) string {
	switch kind {
	case string(domain.EventTaskStatus):
		var s domain.TaskStatusPayload
		if err := json.Unmarshal(payload, &s); err != nil {
			return ""
		}
		out := fmt.Sprintf("— %s → %s", s.From, s.To)
		if s.Reason != "" {
			out += "（" + s.Reason + "）"
		}
		return out
	}
	return ""
}

func shortID(id string) string {
	if id == "" {
		return "—"
	}
	if len(id) <= 12 {
		return id
	}
	return id[:12]
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func compact(raw string) string {
	// 按 rune 截：参数里的中文按字节切会切出半个字符，终端直接显示乱码。
	if utf8.RuneCountInString(raw) <= 160 {
		return raw
	}
	return string([]rune(raw)[:160]) + "…"
}

func errText(err error) string {
	if err == nil {
		return "未知错误"
	}
	return err.Error()
}

// readOnlyView 报告当前用户是在只读围观别人的共享会话。
//
// 条件是：会话共享、有明确所有者、且所有者不是当前用户。未绑定用户的旧会话
// （owner 为空）按旧行为由任何可写调用者操作，不算只读。
func (m *Model) readOnlyView() bool {
	return m.sessionShared && m.sessionOwner != "" && m.sessionOwner != m.user
}
