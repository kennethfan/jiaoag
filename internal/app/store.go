package app

import (
	"context"
	"encoding/json"
	"time"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/store"
)

// Store 是应用层对持久化的全部要求，由 internal/store 实现。
//
// 约定：
//   - 只有应用层开启事务；存储层的每个写方法自身是原子的。
//   - 写方法只能由 App 在 App.commit 内调用。不要在其他地方直接写库并自行
//     广播：提交顺序与广播顺序脱钩后，在线订阅者会丢弃较小的 seq。
//   - 写方法接收要一并提交的事件，返回补齐 Seq 与时间后的事件副本。
//   - 读方法不保证看到正在进行中的写入（WAL 快照隔离）。
type Store interface {
	CreateSession(ctx context.Context, s domain.Session, events []domain.Event) ([]domain.Event, error)
	UpdateSession(ctx context.Context, s domain.Session, events []domain.Event) ([]domain.Event, error)
	SetSessionPrompt(ctx context.Context, s domain.Session, events []domain.Event) ([]domain.Event, error)
	SetSessionMode(ctx context.Context, s domain.Session, events []domain.Event) ([]domain.Event, error)
	SetSessionShared(ctx context.Context, s domain.Session, events []domain.Event) ([]domain.Event, error)
	GetSession(ctx context.Context, id domain.SessionID) (domain.Session, error)
	ListSessions(ctx context.Context) ([]domain.Session, error)
	// SessionsWithActiveTasks 返回仍有未终态任务的会话，供同仓检测。
	SessionsWithActiveTasks(ctx context.Context) ([]domain.Session, error)
	// ListSessionSummaries 是会话管理面板的读模型：会话 + 任务/token 计数。
	ListSessionSummaries(ctx context.Context, workspace string) ([]domain.SessionSummary, error)
	// RenameSession 只改标题（不碰 provider/model，避免改名把期间切换的模型写回旧值）。
	RenameSession(ctx context.Context, s domain.Session, events []domain.Event) ([]domain.Event, error)
	// DeleteSession 永久删除会话与关联数据；有未终态任务时返回 domain.ErrSessionBusy。
	DeleteSession(ctx context.Context, id domain.SessionID) error

	CreateTask(ctx context.Context, t domain.Task, events []domain.Event) ([]domain.Event, error)
	GetTask(ctx context.Context, id domain.TaskID) (domain.Task, error)
	ListTasks(ctx context.Context, sessionID domain.SessionID) ([]domain.Task, error)

	// Apply 原子地应用一次状态迁移：校验迁移、更新投影、写审计、追加事件。
	Apply(ctx context.Context, tr domain.Transition) ([]domain.Event, error)
	// AppendAudit 追加一条独立审计（如 /team-remember 的人工写入）。
	AppendAudit(ctx context.Context, record domain.AuditRecord) error

	// GetApproval 读取审批；不存在时返回 domain.ErrNotFound。
	GetApproval(ctx context.Context, id domain.ApprovalID) (domain.Approval, error)
	// GetToolCall 读取工具调用：审批裁决要用它取回参数，算 allow_session 的键。
	GetToolCall(ctx context.Context, id domain.ToolCallID) (domain.ToolCall, error)
	// PendingApprovals 返回所有未裁决的审批，供启动时清理遗留状态。
	PendingApprovals(ctx context.Context) ([]domain.Approval, error)
	// UnfinishedToolCalls 返回停在非终态、且没有 tool.result 事件的工具调用，
	// 供启动时收尾没有审批行可查的那批。
	UnfinishedToolCalls(ctx context.Context) ([]domain.ToolCall, error)
	// UnfinishedTasks 返回所有还没走到终态的任务，供启动时把幽灵任务标成 canceled。
	UnfinishedTasks(ctx context.Context) ([]domain.Task, error)

	// 多运行时调度：任务占位/租约与运行时心跳（见 app/lease.go）。
	ClaimTask(ctx context.Context, id domain.TaskID, owner string, until time.Time, maxRunning int) (bool, error)
	ReleaseTaskClaim(ctx context.Context, id domain.TaskID, owner string) error
	RenewTaskLeases(ctx context.Context, owner string, until time.Time) (int64, error)
	ExpiredTasks(ctx context.Context, now time.Time) ([]domain.Task, error)
	TaskOwner(ctx context.Context, id domain.TaskID) (string, error)
	RegisterRuntime(ctx context.Context, rt store.Runtime) error
	HeartbeatRuntime(ctx context.Context, id string, now time.Time) error
	RemoveRuntime(ctx context.Context, id string) error
	LiveRuntimes(ctx context.Context, since time.Time) ([]store.Runtime, error)
	// ResolvedApprovalsWithoutToolResult 返回已裁决、但对应工具调用没有
	// tool.result 事件的审批，供启动时的一致性检查报告。
	ResolvedApprovalsWithoutToolResult(ctx context.Context) ([]domain.Approval, error)
	// ProposalByToolCall 按工具调用查变更提案；不存在时返回 domain.ErrNotFound。
	ProposalByToolCall(ctx context.Context, id domain.ToolCallID) (domain.Proposal, error)
	// RecentAudit 返回某个任务最近 limit 条审计记录（按 id 倒序）。
	RecentAudit(ctx context.Context, taskID domain.TaskID, limit int) ([]domain.AuditRecord, error)
	// ListAudit 按 id 升序返回 afterID 之后的审计记录，供只读消费者增量拉取。
	ListAudit(ctx context.Context, afterID int64, limit int) ([]domain.AuditRecord, error)
	// AuditHead 返回当前最大的审计 id。
	AuditHead(ctx context.Context) (int64, error)

	// Replay 返回 Seq 严格大于 from 的事件，按 Seq 升序。
	// limit <= 0 时使用默认批量（200），上限 1000。
	Replay(ctx context.Context, sessionID domain.SessionID, from domain.Seq, limit int) ([]domain.Event, error)

	LastSeq(ctx context.Context, sessionID domain.SessionID) (domain.Seq, error)

	// PendingApprovalPayloads 返回会话里仍然待裁决的 approval.requested 载荷，
	// 供增量订阅补快照。
	PendingApprovalPayloads(ctx context.Context, sessionID domain.SessionID) ([]json.RawMessage, error)

	// ProjectTrust 返回工作区已确认的项目扩展摘要；没有记录时为空串。
	ProjectTrust(ctx context.Context, workspace string) (string, error)
	// TrustProject 记录/替换工作区的项目扩展信任。
	TrustProject(ctx context.Context, workspace, digest string) error
	// RevokeProjectTrust 撤销工作区的项目扩展信任。
	RevokeProjectTrust(ctx context.Context, workspace string) error

	// SessionApproval 判断会话内是否已放行过这组「工具 + 参数原文」。
	SessionApproval(ctx context.Context, sessionID, key string, now time.Time) (bool, error)
	// RememberSessionApproval 记录一次 allow_session 及其过期时间。
	RememberSessionApproval(ctx context.Context, sessionID, key, label string, now, expiresAt time.Time) error
	// ListSessionApprovals 返回会话内仍有效的放行，供 /allow 面板。
	ListSessionApprovals(ctx context.Context, sessionID string, now time.Time) ([]store.SessionApprovalEntry, error)
	// DeleteSessionApproval 撤销一条放行。
	DeleteSessionApproval(ctx context.Context, sessionID, key string) (bool, error)
	// ResolveApprovalDecision 用 CAS 写入裁决，返回是否由本次调用落定。
	GetBackgroundProc(ctx context.Context, id string) (store.BackgroundProc, error)
	MarkBackgroundProc(ctx context.Context, id, status string) error

	// 上下文预算估算系数：按 `provider/model` 跨任务记住上一次的校准结果。
	TokenRatio(ctx context.Context, key string) (float64, error)
	SaveTokenRatio(ctx context.Context, key string, ratio float64) error

	// Stats 是 /metrics 用的只读聚合（会话/任务/事件/审计/后台进程计数）。
	Stats(ctx context.Context) (store.Stats, error)

	// 访问令牌落库：服务端与 admin CLI 共用这一份真相。
	ServerTokens(ctx context.Context) ([]store.ServerToken, error)
	ServerTokenVersion(ctx context.Context) (int64, error)
	ResolveApprovalDecision(ctx context.Context, id domain.ApprovalID,
		decision domain.Decision, source domain.ApprovalSource, note, resolvedBy string,
		at time.Time, hunks []int) (bool, error)
	// PruneSessionApprovals 删除已过期的授权，返回删除条数。
	PruneSessionApprovals(ctx context.Context, now time.Time) (int64, error)

	Close() error
}
