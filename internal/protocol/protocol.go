// Package protocol 定义 jiaoag 客户端与服务端之间的线上契约。
//
// 本包只依赖标准库，不得 import 任何其他 internal 包：两端都靠它编译，
// 任何业务耦合都会把服务端实现泄漏进客户端。
package protocol

import (
	"encoding/json"
	"fmt"
)

// Version 是当前协议版本。两端不一致时客户端必须拒绝连接，而不是尝试降级。
const Version = 1

// 信封类型。
const (
	TypeHello       = "hello"        // S→C：连接建立后的第一帧
	TypeClientHello = "client.hello" // C→S：客户端自报版本
	TypePing        = "ping"         // C→S
	TypePong        = "pong"         // S→C
	TypeError       = "error"        // S→C
	TypeEvent       = "event"        // S→C：会话事件（M1 起使用）

	TypeSessionCreate     = "session.create"      // C→S
	TypeSessionCreated    = "session.created"     // S→C
	TypeSessionUpdate     = "session.update"      // C→S：切换本会话使用的供应商/模型
	TypeSessionUpdated    = "session.updated"     // S→C
	TypeSessionList       = "session.list"        // C→S
	TypeSessionListResult = "session.list.result" // S→C
	// TypeSessionManage 是 /sessions 面板的读模型：只回同一工作区的会话，
	// 并带上任务数、活动任务数与 token 合计。与 session.list 分开是因为后者
	// 被 -c 用来挑「全量更新序里的最近一条」，语义不该被统计需求带偏。
	TypeSessionManage       = "session.manage"        // C→S
	TypeSessionManageResult = "session.manage.result" // S→C
	TypeSessionRename       = "session.rename"        // C→S
	TypeSessionRenamed      = "session.renamed"       // S→C
	TypeSessionPrompt       = "session.prompt"        // C→S，设置会话附加提示
	TypeSessionPrompted     = "session.prompted"      // S→C
	TypeSessionMode         = "session.mode"          // C→S，切换 plan/work/code
	TypeSessionModeSet      = "session.mode.set"      // S→C
	TypeSessionShare        = "session.share"         // C→S，只读共享开关（同工作区可见）
	TypeTeamRemember        = "team.remember"         // C→S，显式追加一条团队记忆（ADR-0071）
	TypeTeamRemembered      = "team.remembered"       // S→C
	TypeSessionDelete       = "session.delete"        // C→S
	TypeSessionDeleted      = "session.deleted"       // S→C
	TypeProviderModels      = "provider.models"       // C→S：列出该会话供应商的可用模型
	// TypeProviderModelsResult 是 provider.models 的响应。
	TypeProviderModelsResult = "provider.models.result" // S→C
	TypeSkillList            = "skill.list"             // C→S：列出技能库（供 /skill 面板）
	TypeSkillListResult      = "skill.list.result"      // S→C
	TypeMCPList              = "mcp.list"               // C→S：列出 MCP server 与运行状态（供 /mcp 面板）
	TypeMCPListResult        = "mcp.list.result"        // S→C
	TypeProcList             = "proc.list"              // C→S：列出后台进程（session_id 为空即全部会话）
	TypeProcListResult       = "proc.list.result"       // S→C
	TypeProcStop             = "proc.stop"              // C→S：停止一个后台进程（跨运行时只投递停止请求）
	TypeProcKill             = "proc.kill"              // C→S：校验启动时间后终止孤儿进程
	TypeProcClean            = "proc.clean"             // C→S：删除一条非 running 的进程记录
	TypeProcActionResult     = "proc.action.result"     // S→C：proc.stop/kill/clean 的结果
	TypeRuntimeInfo          = "runtime.info"           // C→S：运行时自述（策略/后端/预算）
	TypeRuntimeInfoResult    = "runtime.info.result"    // S→C
	TypeAllowanceList        = "allowance.list"         // C→S：列出本会话仍在生效的放行
	TypeAllowanceListResult  = "allowance.list.result"  // S→C
	TypeAllowanceRevoke      = "allowance.revoke"       // C→S：撤销一条放行
	TypeAllowanceRevoked     = "allowance.revoked"      // S→C
	// TypeAuditTail 是只读的审计增量拉取：按 audit.id 游标向后取，供
	// jiaoag events 之类的导出/监控客户端使用。after_id 为负表示只取
	// 当前水位（不返回记录，只给 next_id）。
	TypeAuditTail       = "audit.tail"        // C→S
	TypeAuditTailResult = "audit.tail.result" // S→C
	// TypeEventHead 返回会话当前最后的事件序号，供消费者只订阅新事件。
	TypeEventHead       = "event.head"        // C→S
	TypeEventHeadResult = "event.head.result" // S→C
	// TypeProjectTrust 确认当前工作区的项目级扩展（AGENTS.md、.jiaoag/、
	// .agents/skills）；TypeProjectRevoke 撤销确认。
	TypeProjectTrust    = "project.trust"    // C→S
	TypeProjectRevoke   = "project.revoke"   // C→S
	TypeProjectTrusted  = "project.trusted"  // S→C：确认/撤销后的最新状态
	TypeTaskSubmit      = "task.submit"      // C→S
	TypeTaskQueued      = "task.queued"      // S→C
	TypeTaskCancel      = "task.cancel"      // C→S：取消排队中或运行中的任务
	TypeTaskCanceled    = "task.canceled"    // S→C：取消请求已被接受
	TypeApprovalResolve = "approval.resolve" // C→S：对一次待审批给出裁决
	TypeEventSubscribe  = "event.subscribe"  // C→S
	TypeEventSnapshot   = "event.snapshot"   // S→C：增量订阅时补发非事件态（待审批）
	TypeEventBatch      = "event.batch"      // S→C：回放时打包的多条事件
	// TypeEventUnsubscribe 停掉某会话的推送：换会话时旧订阅不取消的话，
	// 两边事件会混在同一条连接上（subs 是按会话 id 分键的）。
	TypeEventUnsubscribe = "event.unsubscribe" // C→S
)

// 错误码。
const (
	CodeUnauthorized = "unauthorized"
	// CodeForbidden 表示令牌有效但权限不够，例如只读令牌发起写命令。
	CodeForbidden        = "forbidden"
	CodeBadRequest       = "bad_request"
	CodeProtocolMismatch = "protocol_mismatch"
	CodeUnsupported      = "unsupported_type"
	CodeSessionBusy      = "session_busy"
	// CodeQueueFull 表示单会话排队任务已满，客户端稍后重试即可。
	CodeQueueFull = "queue_full"
	// CodeRateLimited 表示该令牌超出每分钱请求上限（server.token_rate_limit）。
	CodeRateLimited = "rate_limited"
	CodeInternal    = "internal"
)

// Envelope 是所有帧的统一信封；Payload 的具体类型由 Type 决定。
type Envelope struct {
	Version int             `json:"v"`
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`

	// 以下字段只出现在服务端事件上。
	SessionID string `json:"session_id,omitempty"`
	Seq       int64  `json:"seq,omitempty"`
	TS        int64  `json:"ts,omitempty"`
}

// New 构造一个信封，payload 为 nil 时省略载荷。
func New(typ string, payload any) (Envelope, error) {
	env := Envelope{Version: Version, Type: typ}
	if payload == nil {
		return env, nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return Envelope{}, fmt.Errorf("编码 %s 载荷失败: %w", typ, err)
	}
	env.Payload = raw
	return env, nil
}

// Decode 把载荷解码进 v。
func (e Envelope) Decode(v any) error {
	if len(e.Payload) == 0 {
		return fmt.Errorf("消息 %s 缺少载荷", e.Type)
	}
	if err := json.Unmarshal(e.Payload, v); err != nil {
		return fmt.Errorf("解码 %s 载荷失败: %w", e.Type, err)
	}
	return nil
}

// HelloPayload 是服务端在连接建立后立即下发的问候帧。
type HelloPayload struct {
	ServerVersion   string `json:"server_version"`
	ProtocolVersion int    `json:"protocol_version"`
	StartedAt       int64  `json:"started_at"`
	Listen          string `json:"listen,omitempty"`
	// User / Role 是当前连接所持令牌绑定的用户与角色（空表示未绑定 / 票据）。
	User string `json:"user,omitempty"`
	Role string `json:"role,omitempty"`
}

// ClientHelloPayload 是客户端自报版本。
type ClientHelloPayload struct {
	ClientVersion   string `json:"client_version"`
	ProtocolVersion int    `json:"protocol_version"`
}

// ErrorPayload 是服务端错误帧的载荷。
type ErrorPayload struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable,omitempty"`
}

// SessionCreatePayload 请求创建一个工作区会话。
type SessionCreatePayload struct {
	Workspace string `json:"workspace"`
	// Roots 是只读附加根（ADR-0036）：只能读，写入与命令仍限主根。
	Roots    []SessionRootPayload `json:"roots,omitempty"`
	Provider string               `json:"provider,omitempty"`
	Model    string               `json:"model,omitempty"`
	Title    string               `json:"title,omitempty"`
}

// SessionUpdatePayload 切换会话后续任务使用的供应商与模型。
// Provider 为空表示沿用当前供应商。
type SessionUpdatePayload struct {
	SessionID string `json:"session_id"`
	Provider  string `json:"provider,omitempty"`
	Model     string `json:"model"`
}

// SessionPromptPayload 设置会话的附加系统提示；Text 为空表示清掉。
type SessionPromptPayload struct {
	SessionID string `json:"session_id"`
	Text      string `json:"text"`
}

// SessionSharePayload 设置会话的只读共享开关（ADR-0070）。
// 只有会话所有者可调用；回执用 session.updated 帧。
type SessionSharePayload struct {
	SessionID string `json:"session_id"`
	Shared    bool   `json:"shared"`
}

// TeamRememberPayload 由人类显式追加一条团队记忆（TUI /team-remember）。
// 回执用 team.remembered 帧；只读令牌与非会话所有者会被拒绝。
type TeamRememberPayload struct {
	SessionID string `json:"session_id"`
	Text      string `json:"text"`
}

// TeamRememberedPayload 是 team.remember 的回执：追加到了哪个文件、写入的条目。
type TeamRememberedPayload struct {
	Path  string `json:"path"`
	Entry string `json:"entry"`
}

// SessionModePayload 切换会话的工作模式（ADR-0068）。
//
// Mode 取 plan / work / code；空串按 work 处理，非法值由服务端拒绝。
type SessionModePayload struct {
	SessionID string `json:"session_id"`
	Mode      string `json:"mode"`
}

// ProviderModelsPayload 请求列出某个会话所属供应商的可用模型。
type ProviderModelsPayload struct {
	SessionID string `json:"session_id"`
}

// ProviderModelsResultPayload 是模型候选列表。Source 说明来源：
// config（配置里写死的 models）或 api（供应商 /models 接口）。
type ProviderModelsResultPayload struct {
	Models []string `json:"models"`
	Source string   `json:"source,omitempty"`
}

// SessionPayload 是会话的线上表示。
// SessionRootPayload 是会话挂载的只读附加根（ADR-0036）。
type SessionRootPayload struct {
	Alias string `json:"alias"`
	Path  string `json:"path"`
}

type SessionPayload struct {
	ID        string               `json:"id"`
	Workspace string               `json:"workspace"`
	Roots     []SessionRootPayload `json:"roots,omitempty"`
	Provider  string               `json:"provider,omitempty"`
	Model     string               `json:"model,omitempty"`
	Title     string               `json:"title,omitempty"`
	// Mode 是会话工作模式（plan / work / code）；空表示 work。
	Mode string `json:"mode,omitempty"`
	// Owner 是创建会话的用户显示名（空 = 未绑定用户的旧会话）。
	Owner string `json:"owner,omitempty"`
	// Shared 为真表示会话已对同工作区成员只读共享。
	Shared bool `json:"shared,omitempty"`
	// PromptAppend 是本会话的附加系统提示（用户自己写的，只影响这一条会话）。
	PromptAppend string `json:"prompt_append,omitempty"`
	CreatedAt    int64  `json:"created_at,omitempty"`
	UpdatedAt    int64  `json:"updated_at,omitempty"`
	// Project 只在 session.created 上出现：工作区里有项目级扩展时带上状态，
	// 让客户端能提示「发现了但未确认」。
	Project *ProjectInfo `json:"project,omitempty"`
}

// ProjectInfo 是项目级扩展的状态与摘要（ADR-0025）。
type ProjectInfo struct {
	Mode     string   `json:"mode,omitempty"`
	Detected bool     `json:"detected"`
	Trusted  bool     `json:"trusted"`
	Loaded   bool     `json:"loaded"`
	Digest   string   `json:"digest,omitempty"`
	Summary  string   `json:"summary,omitempty"`
	Prompts  []string `json:"prompts,omitempty"`
	Skills   []string `json:"skills,omitempty"`
	Servers  []string `json:"servers,omitempty"`
	Error    string   `json:"error,omitempty"`
}

// ProjectActionPayload 是 project.trust / project.revoke 的请求体。
type ProjectActionPayload struct {
	SessionID string `json:"session_id"`
}

// ProjectStatusPayload 是 project.trusted 的响应。
type ProjectStatusPayload struct {
	SessionID string      `json:"session_id"`
	Project   ProjectInfo `json:"project"`
}

// SessionListResultPayload 是 session.list 的响应。
type SessionListResultPayload struct {
	Sessions []SessionPayload `json:"sessions"`
}

// SessionManagePayload 请求会话列表：TUI 面板与命令行工具都用它。
//
// 三种取工作区的方式，按优先级：
//  1. session_id：服务端拿会话本身的工作区去筛选（TUI 面板走这条）；
//  2. all：跨工作区全列（命令行 `-all`）；
//  3. workspace：命令行在没有会话上下文时显式指定目录，服务端会做绝对化。
//
// 第 3 条与 ADR-0039 最初的「只认会话」不同：命令行工具本来就不在任何会话里，
// 而列表只回元数据（标题、计数），不含事件内容，拿得到令牌的人本来也能看到。
type SessionManagePayload struct {
	SessionID string `json:"session_id,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	All       bool   `json:"all,omitempty"`
}

// SessionSummaryPayload 是会话管理面板的一行。
type SessionSummaryPayload struct {
	ID        string `json:"id"`
	Title     string `json:"title,omitempty"`
	Workspace string `json:"workspace"`
	Provider  string `json:"provider,omitempty"`
	Model     string `json:"model,omitempty"`
	// Mode 是会话工作模式（plan / work / code）；空表示 work。
	Mode string `json:"mode,omitempty"`
	// Owner 是创建会话的用户显示名；Shared 表示只读共享（他人只读可见）。
	Owner  string `json:"owner,omitempty"`
	Shared bool   `json:"shared,omitempty"`
	// Tasks 是任务总数，ActiveTasks 是其中未终态的（queued/running/waiting_approval）。
	// 有活动任务的会话既不能切走也不能删：切走会让审批面板错位，删掉会把
	// 还在跑的 goroutine 甩在后面。
	Tasks            int   `json:"tasks"`
	ActiveTasks      int   `json:"active_tasks,omitempty"`
	PromptTokens     int   `json:"prompt_tokens,omitempty"`
	CompletionTokens int   `json:"completion_tokens,omitempty"`
	CreatedAt        int64 `json:"created_at,omitempty"`
	UpdatedAt        int64 `json:"updated_at,omitempty"`
}

// SessionManageResultPayload 是 session.manage 的响应。
type SessionManageResultPayload struct {
	Sessions []SessionSummaryPayload `json:"sessions"`
}

// SessionRenamePayload 改会话标题；空标题表示清掉标题。
type SessionRenamePayload struct {
	SessionID string `json:"session_id"`
	Title     string `json:"title"`
}

// SessionDeletePayload 请求永久删除会话。
type SessionDeletePayload struct {
	SessionID string `json:"session_id"`
}

// SessionDeletedPayload 是 session.delete 的响应。
type SessionDeletedPayload struct {
	SessionID string `json:"session_id"`
}

// EventUnsubscribePayload 取消某会话的事件推送。
type EventUnsubscribePayload struct {
	SessionID string `json:"session_id"`
}

// TaskSubmitPayload 提交一个任务。
type TaskSubmitPayload struct {
	SessionID string `json:"session_id"`
	Text      string `json:"text"`
	// Skills 是用户显式点名的技能：服务端会把正文直接注入这次任务，
	// 不依赖模型自己决定要不要加载。
	Skills []string `json:"skills,omitempty"`
	// Provider/Model 只覆盖这一次任务；空表示跟随会话当前设置。
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
}

// SkillListPayload 请求技能库列表。
type SkillListPayload struct {
	SessionID string `json:"session_id"`
}

// SkillInfo 是技能列表里的一项。
type SkillInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Manual 表示 SKILL.md 声明了 disable-model-invocation：模型不会自动挑，
	// 只能由用户显式指定。
	Manual bool `json:"manual,omitempty"`
}

// SkillListResultPayload 是 skill.list 的响应。
type SkillListResultPayload struct {
	Skills []SkillInfo `json:"skills"`
}

// MCPListPayload 请求当前工作区的 MCP server 列表。
type MCPListPayload struct {
	SessionID string `json:"session_id"`
}

// MCPServerInfo 是一台 MCP server 的线上表示。只读：面板据此展示，不能改。
type MCPServerInfo struct {
	Name string `json:"name"`
	// Command 是完整启动命令（argv 拼一行），方便认出这台 server 是什么。
	Command string `json:"command"`
	Dir     string `json:"dir,omitempty"`
	// Trust 为真表示配置即信任、调用免审批（仍记审计）；为假则逐次审批。
	Trust bool `json:"trust"`
	// Source 是来源：config（全局配置）或 project（工作区的 .jiaoag/mcp.yaml）。
	Source string `json:"source"`
	// Connected 表示该工作区里它的子进程已经连上过；未用到时是 false。
	Connected bool   `json:"connected"`
	Version   string `json:"version,omitempty"`
	Tools     int    `json:"tools"`
	TimeoutMS int    `json:"timeout_ms,omitempty"`
}

// MCPListResultPayload 是 mcp.list 的响应。
type MCPListResultPayload struct {
	Servers []MCPServerInfo `json:"servers"`
}

// AuditTailPayload 请求 after_id 之后的审计记录。
//
// AfterID 为负时不返回记录，只回当前水位（next_id）——tail 的「从现在开始」
// 语义靠它实现，避免把历史整库倒出来。
type AuditTailPayload struct {
	AfterID int64 `json:"after_id"`
	Limit   int   `json:"limit,omitempty"`
}

// AuditRecordPayload 是一条审计记录的线上表示。只读、不可改。
type AuditRecordPayload struct {
	ID    int64  `json:"id"`
	At    int64  `json:"at"` // Unix 毫秒
	Actor string `json:"actor"`
	// Principal 是操作人显示名；空 = 旧数据或策略/系统类动作。
	Principal  string `json:"principal,omitempty"`
	Action     string `json:"action"`
	TaskID     string `json:"task_id,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	ToolCallID string `json:"tool_call_id,omitempty"`
	// Detail 是原始 JSON，字段随 action 变化（argv、路径、策略版本等）。
	Detail json.RawMessage `json:"detail,omitempty"`
}

// AuditTailResultPayload 是 audit.tail 的响应。
type AuditTailResultPayload struct {
	Records []AuditRecordPayload `json:"records"`
	// NextID 是下次请求该带的 after_id；没有记录时等于当前水位。
	NextID int64 `json:"next_id"`
}

// EventHeadPayload 查询某个会话当前最后的事件序号。
type EventHeadPayload struct {
	SessionID string `json:"session_id"`
}

// EventHeadResultPayload 是 event.head 的响应。
type EventHeadResultPayload struct {
	Seq int64 `json:"seq"`
}

// TaskCancelPayload 请求取消一个任务。任务已终止时是幂等的空操作。
type TaskCancelPayload struct {
	SessionID string `json:"session_id"`
	TaskID    string `json:"task_id"`
}

// TaskPayload 是任务的线上表示。
type TaskPayload struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	Status    string `json:"status"`
	Prompt    string `json:"prompt,omitempty"`
	CreatedAt int64  `json:"created_at,omitempty"`
}

// EventSubscribePayload 请求从 from_seq 之后开始订阅事件。
// 服务端顺序固定为：先订阅进缓冲 → 回放 → 刷缓冲按 seq 去重。
type EventSubscribePayload struct {
	SessionID string `json:"session_id"`
	FromSeq   int64  `json:"from_seq"`
	// Batch 表示客户端能处理 event.batch：回放时把一批事件装进一帧，
	// 客户端一次应用、只重绘一次。不设时仍逐条下发，兼容老客户端。
	Batch bool `json:"batch,omitempty"`
}

// StreamEventPayload 是 event 帧的载荷：信封带 seq 与 session_id，
// 载荷只描述事件本身。
type StreamEventPayload struct {
	Kind   string `json:"kind"`
	TaskID string `json:"task_id,omitempty"`
	// Seq 只在 event.batch 的条目里使用：批量帧的外层只有一个 Seq，
	// 逐条事件需要各自的序号才能去重与推进 lastSeq。
	Seq     int64           `json:"seq,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// EventBatchPayload 是回放时把多条事件打包成一帧的载荷。
//
// 一条事件一帧会让客户端每帧重绘一次：几百条历史滚过去就是「刷屏」。
// 打包之后客户端在同一次循环里应用完再画，只出现一帧。实时推送仍逐条发。
type EventBatchPayload struct {
	Events []StreamEventPayload `json:"events"`
}

// EventSnapshotPayload 是增量订阅（from_seq>0）在回放之后补发的一次快照。
//
// 事件日志能重建历史，但重建不了「断线前就已经发生、之后不会再产生事件」
// 的状态：待审批的 approval.requested 早于 from_seq，错过就永远不会再出现。
// 快照只补这类非事件态；它不推进 seq，也不替代事件。
type EventSnapshotPayload struct {
	// HeadSeq 是快照时刻会话最后一条事件的 seq，供客户端判断自己的
	// from_seq 是否已经越过服务端（数据库被重建等）。
	HeadSeq int64 `json:"head_seq"`
	// Reset 为真表示 from_seq 超过 HeadSeq：客户端必须清空本地视图、
	// 从 0 重新订阅。此时 Pending 为空。
	Reset bool `json:"reset,omitempty"`
	// Pending 是仍然待裁决的 approval.requested 原始载荷（按请求顺序）。
	Pending []StreamEventPayload `json:"pending,omitempty"`
}

// ApprovalResolvePayload 是用户对一次待审批的裁决。
//
// 服务端只回一条 approval.resolved 事件（不是回执帧）：裁决的结果是事件日志
// 的一部分，多一条回执帧就等于给同一件事开两条投递路径，迟早不一致。
type ApprovalResolvePayload struct {
	SessionID  string `json:"session_id"`
	ApprovalID string `json:"approval_id"`
	// Decision 取 allow_once | allow_session | deny。
	Decision string `json:"decision"`
	Note     string `json:"note,omitempty"`
	// Hunks 是要应用的块下标（0 起）。省略表示整份 diff；显式给出时只有这些块
	// 会被写入。allow_session 与 hunks 同时出现时按 allow_once 处理：部分应用
	// 是一次性决定，不该变成「同类请求以后都放行」。
	Hunks []int `json:"hunks,omitempty"`
}

// ProcInfo 是 /ps 面板看到的一条后台进程。Argv 只用于展示：属主失联后
// 没有它根本判断不出这条进程是什么。
type ProcInfo struct {
	ID            string   `json:"id"`
	SessionID     string   `json:"session_id"`
	Owner         string   `json:"owner"`
	PID           int      `json:"pid"`
	Argv          []string `json:"argv,omitempty"`
	OutputPath    string   `json:"output_path,omitempty"`
	Status        string   `json:"status"`
	StartedAt     int64    `json:"started_at"`
	StopRequested bool     `json:"stop_requested,omitempty"`
}

// ProcListPayload 的 SessionID 为空时列全部会话的进程。
type ProcListPayload struct {
	SessionID string `json:"session_id,omitempty"`
}

type ProcListResultPayload struct {
	Procs []ProcInfo `json:"procs"`
}

type ProcActionPayload struct {
	ID string `json:"id"`
}

// ProcActionResultPayload 说明这次动作是就地完成还是只投递给了属主。
// AllowanceListPayload 请求本会话的放行列表；SessionID 空时回退信封上的会话。
type AllowanceListPayload struct {
	SessionID string `json:"session_id,omitempty"`
}

// AllowanceEntry 是一条放行：label 给人看，key 用于撤销。
type AllowanceEntry struct {
	Key       string `json:"key"`
	Label     string `json:"label,omitempty"`
	ExpiresAt int64  `json:"expires_at"` // 毫秒时间戳
}

// AllowanceListResultPayload 按过期时间升序返回。
type AllowanceListResultPayload struct {
	Entries []AllowanceEntry `json:"entries"`
}

// AllowanceRevokePayload 撤销一条放行。
type AllowanceRevokePayload struct {
	SessionID string `json:"session_id,omitempty"`
	Key       string `json:"key"`
}

// AllowanceRevokedPayload 是撤销结果；Removed=false 表示这条已经不存在。
type AllowanceRevokedPayload struct {
	Key     string `json:"key"`
	Removed bool   `json:"removed"`
}

type ProcActionResultPayload struct {
	ID      string `json:"id"`
	Local   bool   `json:"local,omitempty"`
	Message string `json:"message,omitempty"`
}

// ProviderPrice 是一个供应商的计费单价。
type ProviderPrice struct {
	Name string `json:"name"`
	// InputPerMTok / OutputPerMTok 单位是美元 / 百万 token。
	InputPerMTok  float64 `json:"input_per_mtok"`
	OutputPerMTok float64 `json:"output_per_mtok"`
}

// RuntimeInfoPayload 是运行时的自述：它现在受什么规则约束、命令在哪执行、
// 写入要不要审批、预算多大、接了哪些工具来源。
//
// 这些信息此前只能靠配置文件与启动日志推断，而它们恰恰决定了 agent 的
// 「行为边界」——换个后端或清了白名单，同一个 prompt 的后果完全不同。
type RuntimeInfoPayload struct {
	Kind          string `json:"kind,omitempty"` // embedded / serve
	RuntimeID     string `json:"runtime_id,omitempty"`
	Workspace     string `json:"workspace,omitempty"`
	ServerVersion string `json:"server_version,omitempty"`

	PolicyVersion string `json:"policy_version,omitempty"`
	PolicyHash    string `json:"policy_hash,omitempty"`
	PolicyRules   int    `json:"policy_rules,omitempty"`
	Backend       string `json:"backend,omitempty"`
	WriteApproval string `json:"write_approval,omitempty"`
	ProjectMode   string `json:"project_mode,omitempty"`

	// 团队资产（team.dir，ADR-0071）：未配置时 TeamDir 为空。
	TeamDir     string `json:"team_dir,omitempty"`
	TeamPrompts int    `json:"team_prompts,omitempty"`
	TeamSkills  int    `json:"team_skills,omitempty"`
	TeamMemory  bool   `json:"team_memory,omitempty"`
	TeamDigest  string `json:"team_digest,omitempty"`

	MaxRounds           int    `json:"max_rounds"`
	MaxConcurrentTasks  int    `json:"max_concurrent_tasks,omitempty"`
	ContextBudgetTokens int    `json:"context_budget_tokens,omitempty"`
	ApprovalTTL         string `json:"approval_ttl,omitempty"`

	// Providers 是各供应商的计价（每百万 token，美元），DefaultProvider 是
	// 会话没指定供应商时的那个。界面据此把 token 折算成花费——价格来自配置，
	// 不是从响应里猜的。
	Providers       []ProviderPrice `json:"providers,omitempty"`
	DefaultProvider string          `json:"default_provider,omitempty"`

	BuiltinTools int `json:"builtin_tools,omitempty"`
	MCPServers   int `json:"mcp_servers,omitempty"`
	Plugins      int `json:"plugins,omitempty"`
	Skills       int `json:"skills,omitempty"`
	ManualSkills int `json:"manual_skills,omitempty"`

	DBPath string `json:"db_path,omitempty"`
}
