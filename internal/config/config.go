// Package config 负责加载配置并解析密钥来源。
//
// 配置默认位于 ~/.config/jiaoag/config.yaml；所有路径支持 ~ 展开，
// 所有密钥支持三种写法：明文、$ENV_NAME、file:/abs/path。
package config

import (
	"crypto/tls"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	notifypkg "github.com/kennethfan/jiaoag/internal/notify"
	"github.com/kennethfan/jiaoag/internal/policyfeed"
)

// AppName 同时用于目录名与二进制名前缀。
const AppName = "jiaoag"

//go:embed example.yaml
var exampleYAML []byte

// Config 是服务端与客户端共享的配置结构。
type Config struct {
	Server    Server     `yaml:"server"`
	Storage   Storage    `yaml:"storage"`
	Agent     Agent      `yaml:"agent"`
	Policy    Policy     `yaml:"policy"`
	Exec      Exec       `yaml:"exec"`
	Providers []Provider `yaml:"providers"`
	MCP       MCP        `yaml:"mcp"`
	Notify    Notify     `yaml:"notify"`
	IM        IM         `yaml:"im"`
	Plugins   Plugins    `yaml:"plugins"`
	Project   Project    `yaml:"project"`
	Team      Team       `yaml:"team"`
}

// Team 是跨项目的团队资产目录（team.dir，ADR-0071）：一个可选的目录（通常
// 是团队 git 仓库），里面放 prompts/、skills/、memory.md。不配置时行为与今天一致。
type Team struct {
	Dir string `yaml:"dir"`
}

// IM 让审批可以被聊天里的一次点击完成（ADR-0064）。
//
// 它是 notify 之外的另一条通道：webhook 给脚本，IM 给人。两条互不影响，
// 只配其中之一也能用。
type IM struct {
	Feishu   FeishuIM   `yaml:"feishu"`
	DingTalk DingTalkIM `yaml:"dingtalk"`
	WeCom    WeComIM    `yaml:"wecom"`
}

// DingTalkIM 是钉钉机器人的配置。走 Stream 模式，不需要公网。
//
// 只有「消息 + 回复 1/2」，没有交互卡片：钉钉的卡片必须先到卡片平台建模板，
// 那一步不适合塞进配置里。
type DingTalkIM struct {
	Enabled        *bool  `yaml:"enabled"`
	ClientID       string `yaml:"client_id"`
	ClientSecret   Secret `yaml:"client_secret"`
	RobotCode      string `yaml:"robot_code"`
	ConversationID string `yaml:"conversation_id"`
	// AllowedStaffIDs 是允许裁决的 staffId 列表；空表示该群里谁回复都行。
	AllowedStaffIDs []string `yaml:"allowed_staff_ids"`
}

// Configured 报告是否填了钉钉必需的字段。
func (d DingTalkIM) Configured() bool {
	return strings.TrimSpace(d.ClientID) != "" || strings.TrimSpace(d.ConversationID) != ""
}

// IsEnabled 报告是否启用：显式 enabled 优先，否则「填了 client_id 就算启用」。
func (d DingTalkIM) IsEnabled() bool {
	if d.Enabled != nil {
		return *d.Enabled
	}
	return d.Configured()
}

// WeComIM 是企业微信「智能机器人」的配置。同样走长连接，不需要公网。
type WeComIM struct {
	Enabled      *bool    `yaml:"enabled"`
	BotID        string   `yaml:"bot_id"`
	Secret       Secret   `yaml:"secret"`
	ChatID       string   `yaml:"chat_id"`
	AllowedUsers []string `yaml:"allowed_users"`
	// UseCard 为 false 时只发 markdown（回复 1/2），不发按钮卡片。
	UseCard *bool `yaml:"use_card"`
}

// Configured 报告是否填了企业微信必需的字段。
func (w WeComIM) Configured() bool {
	return strings.TrimSpace(w.BotID) != "" || strings.TrimSpace(w.ChatID) != ""
}

// IsEnabled 报告是否启用：显式 enabled 优先，否则「填了 bot_id 就算启用」。
func (w WeComIM) IsEnabled() bool {
	if w.Enabled != nil {
		return *w.Enabled
	}
	return w.Configured()
}

// FeishuIM 是飞书自建应用机器人的配置。
//
// 用长连接接收卡片回调与群消息，因此不需要公网地址、证书或反代。
type FeishuIM struct {
	Enabled *bool  `yaml:"enabled"`
	AppID   string `yaml:"app_id"`
	// AppSecret 是应用凭证，写法同其他密钥：明文 / $ENV_NAME / file:/path。
	AppSecret Secret `yaml:"app_secret"`
	// ChatID 是审批卡片推往的群（oc_ 开头）。只接受这个群里的回复。
	ChatID string `yaml:"chat_id"`
	// AllowedUsers 是允许裁决的 open_id 列表；空表示该群里谁点都行。
	AllowedUsers []string `yaml:"allowed_users"`
	// Domain 为 Lark 国际版基地址（如 https://open.larksuite.com），留空用飞书。
	Domain string `yaml:"domain"`
}

// Configured 报告是否填了飞书必需的字段。
func (f FeishuIM) Configured() bool {
	return strings.TrimSpace(f.AppID) != "" || strings.TrimSpace(f.ChatID) != ""
}

// IsEnabled 报告是否启用：显式 enabled 优先，未设置时「填了 app_id 就算启用」。
//
// 默认关闭而不是默认开启：没配机器人却去连飞书，只会在日志里刷一堆失败。
func (f FeishuIM) IsEnabled() bool {
	if f.Enabled != nil {
		return *f.Enabled
	}
	return f.Configured()
}

// Project 控制工作区里的项目级扩展（AGENTS.md、.jiaoag/、.agents/skills）。
//
// 这些内容来自仓库，可能不是自己写的，所以默认 ask：检出项目内容后先确认
// 一次（按 workspace + 内容摘要记录），确认前整体跳过。auto 用于自己的
// 仓库或 CI，off 用于批量巡检不可信仓库。
type Project struct {
	Mode string `yaml:"mode"`
}

// 项目级扩展的生效模式。
const (
	ProjectAsk  = "ask"
	ProjectAuto = "auto"
	ProjectOff  = "off"
)

// MCP 是外部工具来源的启动配置（ADR-0014）。只支持 stdio。
type MCP struct {
	Servers []MCPServer `yaml:"servers"`
}

// MCPServer 是一台 stdio MCP server。
type MCPServer struct {
	// Name 是工具前缀与审计来源，只允许 [A-Za-z0-9_-]。
	Name string `yaml:"name"`
	// Command 与 Args 拼接成 argv，不经过 shell。
	Command string   `yaml:"command"`
	Args    []string `yaml:"args"`
	// Env 是追加到宿主环境之上的变量（明文）；密钥建议用 ${VAR} 由调用方
	// 启动 server 前注入，而不是写进配置文件。
	Env map[string]string `yaml:"env"`
	// Dir 是子进程工作目录；支持 ~ 展开。
	Dir string `yaml:"dir"`
	// TimeoutSeconds 是单次 tools/call 的上限，默认 60，范围 1–600。
	TimeoutSeconds int `yaml:"timeout_s"`
	// Trust 取 allow（默认：配置即信任，调用免审但记审计）或 ask（每次审批）。
	Trust string `yaml:"trust"`
	// Tools 过滤这台 server 暴露的工具，名字用 server 自己的原名（不含 mcp__ 前缀）。
	Tools MCPServerTools `yaml:"tools"`
	// Enabled 默认 true；显式 false 用于临时停用而不删配置。
	Enabled *bool `yaml:"enabled"`
}

// MCPServerTools 决定哪些工具能进注册表。Include 非空时只保留列出的，
// 再减去 Exclude；两个列表都为空表示全部保留。过滤发生在连接之后、进注册表之前，
// 被剔掉的工具模型根本看不见（用来做只读接入，如 LSP server 的 edit_file）。
type MCPServerTools struct {
	Include []string `yaml:"include"`
	Exclude []string `yaml:"exclude"`
}

// IsEnabled 返回是否启用，未配置视为启用。
func (s MCPServer) IsEnabled() bool { return s.Enabled == nil || *s.Enabled }

// ToolFilter 返回去掉空白的工具过滤列表。名字按 server 自己的原名精确匹配
// （大小写敏感），不含 mcp__ 前缀。
func (s MCPServer) ToolFilter() (include, exclude []string) {
	return trimNames(s.Tools.Include), trimNames(s.Tools.Exclude)
}

func trimNames(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, name := range in {
		if name = strings.TrimSpace(name); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// Policy 是本地权限规则的位置。外部规则只能收紧（ADR-0010）。
type Policy struct {
	Dir string `yaml:"dir"`
	// Feed 是可选的签名规则 feed（ADR-0032）。只收紧，所以来源不可信也不会
	// 放宽任何东西；但仍要求签名，避免有人往规则目录里塞文件。
	Feed PolicyFeed `yaml:"feed"`
}

// PolicyFeed 描述规则 feed 的来源与信任根。
type PolicyFeed struct {
	// URL 支持 http(s) 与 file://，签名约定在同址加 .sig 后缀。
	URL string `yaml:"url"`
	// Keys 是 ed25519 公钥（base64），可配多把用于轮换。
	Keys []string `yaml:"keys"`
}

// Plugins 是第三方 stdio 插件（ADR-0034）。
//
// 插件是可执行文件，与宿主同权限，不是沙箱；写入与命令仍走宿主的审批、沙箱
// 与审计。只支持本机进程，不支持远程插件。
type Plugins struct {
	Servers []PluginServer `yaml:"servers"`
}

// PluginServer 是一台插件进程。
type PluginServer struct {
	Name string `yaml:"name"`
	// Command 是程序路径或 PATH 里的名字，不经过 shell。
	Command string            `yaml:"command"`
	Args    []string          `yaml:"args"`
	Env     map[string]string `yaml:"env"`
	// Dir 是子进程的工作目录，支持 ~ 与相对配置文件目录的写法由使用者保证。
	Dir string `yaml:"dir"`
	// TimeoutSeconds 是单次 prepare/execute 的等待上限。
	TimeoutSeconds int   `yaml:"timeout_s"`
	Enabled        *bool `yaml:"enabled"`
}

// IsEnabled 返回插件是否启用；未写视为启用。
func (p PluginServer) IsEnabled() bool { return p.Enabled == nil || *p.Enabled }

// Notify 配置需要人关注时的 webhook。
type Notify struct {
	Webhooks []Webhook `yaml:"webhooks"`
}

// Webhook 是一个外部通知端点。
//
// 只推「等人审批」和「任务终态」两类事件：它们是人不在电脑前时需要知道的，
// 其余事件看一眼 TUI 就够了，推出去只是噪音。
type Webhook struct {
	Name string `yaml:"name"`
	URL  string `yaml:"url"`
	// Secret 非空时会用 HMAC-SHA256 对请求体签名，接收方可用同一 secret 校验
	// 来源；不配也能用，只是接收方无法区分是不是伪造的请求。
	Secret Secret `yaml:"secret"`
	// Events 取 approval / completed / failed / canceled，留空表示全部。
	Events []string `yaml:"events"`
	// MinSeverity 取 critical / info（默认 info）。critical 只收需要人动手的
	// 那部分：审批与失败；完成与取消不再打扰。
	MinSeverity    string `yaml:"min_severity"`
	TimeoutSeconds int    `yaml:"timeout_s"`
	Enabled        *bool  `yaml:"enabled"`
}

// IsEnabled 报告该端点是否启用（未配置视为启用）。
func (w Webhook) IsEnabled() bool { return w.Enabled == nil || *w.Enabled }

// Exec 是命令执行的约束。
type Exec struct {
	// Backend 取 direct（v1 唯一实现）。降级必须显式，不能静默回退。
	Backend string `yaml:"backend"`
	// TimeoutSeconds 是单条命令的默认超时；单次调用可降到 1s、升到 600s。
	TimeoutSeconds int `yaml:"timeout_s"`
	// EventLimit 是进事件的输出上限，必须低于 agent 的 8 KB 截断阈值。
	EventLimit int `yaml:"event_limit"`
	// LogLimit 是全文日志的磁盘上限。
	LogLimit int `yaml:"log_limit"`
	// Limits 是单条命令的资源上限；零值表示不限制（保持历史行为）。
	Limits ExecLimits `yaml:"limits"`
}

// MinExecMemoryMB 是 memory_mb 的最小可配置值：再低会把普通的编译/测试
// 一起挡掉，比不设更烦人。
const MinExecMemoryMB = 64

// ExecLimits 是命令级资源限制。0 表示该项不限制。
type ExecLimits struct {
	// CPUSeconds 限制单个进程的 CPU 时间（RLIMIT_CPU / ulimit -t）。
	CPUSeconds int `yaml:"cpu_seconds"`
	// MemoryMB 限制地址空间（RLIMIT_AS / ulimit -v）。
	MemoryMB int `yaml:"memory_mb"`
	// MaxFiles 限制打开的文件句柄数（RLIMIT_NOFILE / ulimit -n）。
	MaxFiles int `yaml:"max_files"`
}

// 执行默认值。EventLimit 刻意压在 agent 的 8 KB 阈值上：超出就会被二次
// 截断成 6 KB，等于白留一份没用的中段。
const (
	DefaultExecBackend  = "direct"
	SandboxExecBackend  = "sandbox"
	DefaultEventLimit   = 8 << 10
	DefaultExecLogLimit = 4 << 20
	// MaxExecEventLimit 对齐 agent 的 8 KB 工具结果阈值：再大也会被二次
	// 截成首 4 KB + 尾 2 KB，等于白留一段永远到不了模型的中段。
	MaxExecEventLimit     = 8 << 10
	MaxExecTimeoutSeconds = 600
)

// Server 是监听与鉴权配置。
type Server struct {
	Listen string `yaml:"listen"`
	// Token 是单个访问令牌，等同于 tokens 里一条名为 default 的可写令牌。
	Token Secret `yaml:"token"`
	// Tokens 是命名令牌列表。与 Token 可同时存在；只读令牌只能看，不能改。
	Tokens []ServerToken `yaml:"tokens"`
	// TLSCert / TLSKey 同时配置才启用 TLS（wss）。只配一个会报错，
	// 避免出现「以为加密了、其实是明文」的部署。
	TLSCert string `yaml:"tls_cert"`
	TLSKey  string `yaml:"tls_key"`
	// TokenRateLimit 是单个令牌的请求速率上限（次/分钟），覆盖 WS 消息与
	// 需要令牌的 HTTP 抓取。nil 用 DefaultTokenRateLimit，显式 0 表示不限。
	TokenRateLimit *int `yaml:"token_rate_limit"`
	// PublicURL 是外部可访问的基地址（如 https://jiaog.example.com），用于把
	// 审批票据拼成手机上能打开的绝对链接。不配则 webhook 不带 approval_url。
	PublicURL string `yaml:"public_url"`
	// ApprovalSecret 是审批票据的 HMAC 密钥。未配置时自动生成到数据目录，
	// 多运行时共用一个数据目录即共用同一份（ADR-0063）。
	ApprovalSecret Secret `yaml:"approval_secret"`
	// ApprovalTicketTTL 是审批票据的有效期，空表示默认 30m。
	ApprovalTicketTTL string `yaml:"approval_ticket_ttl"`
}

// DefaultTokenRateLimit 是单令牌每分钟允许的请求数。
//
// 600 对正常用法（TUI 每条消息、events 每秒一次审计轮询、Prometheus 每 15s
// 抓一次）足够宽松；它挡的是「一个泄漏的只读令牌把 CPU 打满」这种事故。
const DefaultTokenRateLimit = 600

// TokenRateLimitValue 返回生效的速率上限；0 表示不限。
func (s Server) TokenRateLimitValue() int {
	if s.TokenRateLimit == nil {
		return DefaultTokenRateLimit
	}
	return *s.TokenRateLimit
}

// ServerToken 是一个命名访问令牌。
//
// ReadOnly 的令牌只能读：订阅事件、拉审计、列会话、查模型与 MCP 状态；
// 提交任务、裁决审批、改会话、信任项目一律拒绝。导出工具该用它。
type ServerToken struct {
	Name  string `yaml:"name"`
	Value Secret `yaml:"value"`
	// ReadOnly 为 true 时禁止一切写操作。默认 false（与历史行为一致）。
	ReadOnly bool `yaml:"read_only"`
	// User 是令牌绑定的用户名（显示名），用于审计归因与"谁在操作"。
	// 允许为空：旧配置升级时不需要立刻补人。
	User string `yaml:"user"`
	// Role 是令牌的角色：admin / member / viewer；空表示按 ReadOnly 推断
	// （可写 = member，只读 = viewer）。
	Role string `yaml:"role"`
}

// 角色取值。viewer 等价于只读；admin 在 member 之上多出管理动作的资格
// （具体动作由上层判定）；member 是今天「可写令牌」的全部能力。
const (
	RoleAdmin  = "admin"
	RoleMember = "member"
	RoleViewer = "viewer"
)

// EffectiveRole 返回令牌生效的角色，并处理旧配置的兼容与冲突：
//   - Role 为空：ReadOnly 为真 → viewer，否则 member；
//   - Role 显式给了非法值时原样返回（校验阶段会报错）；
//   - ReadOnly 为真而 Role 是 admin/member：按更严格的 viewer 算，绝不静默放宽。
func (t ServerToken) EffectiveRole() string {
	role := strings.TrimSpace(t.Role)
	if role == "" {
		if t.ReadOnly {
			return RoleViewer
		}
		return RoleMember
	}
	if t.ReadOnly && role != RoleViewer {
		return RoleViewer
	}
	return role
}

// EffectiveReadOnly 报告令牌是否只能读：viewer 角色一律只读。
func (t ServerToken) EffectiveReadOnly() bool {
	return t.EffectiveRole() == RoleViewer
}

// AllTokens 把 token 与 tokens 合并成一份列表：token 视作名为 default 的可写令牌。
func (s Server) AllTokens() []ServerToken {
	var out []ServerToken
	if s.Token != "" {
		// 旧配置的单个 token 视作 default 用户、admin 角色：升级不破坏现有环境。
		out = append(out, ServerToken{Name: "default", Value: s.Token, User: "default", Role: RoleAdmin})
	}
	out = append(out, s.Tokens...)
	return out
}

// ClientToken 返回客户端默认使用的令牌：优先 server.token，否则第一个可写令牌。
// 只配置了只读令牌时返回错误——那台服务端不接受写操作，客户端拿它没有意义。
func (s Server) ClientToken() (Secret, error) {
	if s.Token != "" {
		return s.Token, nil
	}
	for _, t := range s.Tokens {
		if !t.EffectiveReadOnly() {
			return t.Value, nil
		}
	}
	return "", errors.New("server.token 未配置，且 server.tokens 里没有可写令牌")
}

// TLSEnabled 报告是否配置了证书对。
func (s Server) TLSEnabled() bool { return s.TLSCert != "" && s.TLSKey != "" }

// validateApprovalLinks 校验移动端审批的部署参数：链接基地址必须是 http(s)
// 且不带尾部斜杠（拼接时统一补 /m/a/…），票据有效期限制在 1 分钟到 24 小时。
func (c *Config) validateApprovalLinks() error {
	if raw := strings.TrimSpace(c.Server.PublicURL); raw != "" {
		u, err := url.Parse(raw)
		if err != nil {
			return fmt.Errorf("server.public_url 不是合法地址: %w", err)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return fmt.Errorf("server.public_url 只支持 http/https，当前为 %q", u.Scheme)
		}
		if u.Host == "" {
			return fmt.Errorf("server.public_url 缺少主机名: %q", raw)
		}
		u.Path = strings.TrimRight(u.Path, "/")
		c.Server.PublicURL = strings.TrimRight(u.String(), "/")
	}
	if raw := strings.TrimSpace(c.Server.ApprovalTicketTTL); raw != "" {
		ttl, err := time.ParseDuration(raw)
		if err != nil {
			return fmt.Errorf("server.approval_ticket_ttl 不是合法时长（如 30m）: %w", err)
		}
		if ttl < time.Minute || ttl > 24*time.Hour {
			return fmt.Errorf("server.approval_ticket_ttl 必须在 1m 到 24h 之间，当前为 %q", raw)
		}
	}
	if c.Server.ApprovalSecret != "" {
		if _, err := c.Server.ApprovalSecret.Resolve(); err != nil {
			return fmt.Errorf("server.approval_secret: %w（支持明文 / $ENV_NAME / file:/path）", err)
		}
	}
	return nil
}

// ApprovalTicketTTLDuration 返回票据有效期，未配置时用 30 分钟。
func (s Server) ApprovalTicketTTLDuration() time.Duration {
	if raw := strings.TrimSpace(s.ApprovalTicketTTL); raw != "" {
		if ttl, err := time.ParseDuration(raw); err == nil && ttl > 0 {
			return ttl
		}
	}
	return 30 * time.Minute
}

// validateTLS 校验证书对：两个都配或都不配，且能真正加载。
//
// 启动时就解析，是为了把「证书路径写错」挡在监听之前——否则错误要等
// 第一个连接进来才暴露，看着像客户端问题。
func (c *Config) validateTLS() error {
	cert, key := strings.TrimSpace(c.Server.TLSCert), strings.TrimSpace(c.Server.TLSKey)
	switch {
	case cert == "" && key == "":
		return nil
	case cert == "" || key == "":
		return errors.New("server.tls_cert 与 server.tls_key 必须同时配置")
	}
	certPath, err := ExpandHome(cert)
	if err != nil {
		return fmt.Errorf("server.tls_cert: %w", err)
	}
	keyPath, err := ExpandHome(key)
	if err != nil {
		return fmt.Errorf("server.tls_key: %w", err)
	}
	if _, err := tls.LoadX509KeyPair(certPath, keyPath); err != nil {
		return fmt.Errorf("server.tls_cert/tls_key 无法加载: %w", err)
	}
	c.Server.TLSCert, c.Server.TLSKey = certPath, keyPath
	return nil
}

// Storage 是持久化位置。
type Storage struct {
	DBPath    string `yaml:"db_path"`
	OutputDir string `yaml:"output_dir"`
	// RetentionDays 是会话保留天数：超过这个天数、且所有任务都终态的会话会被
	// 整块删除。0 表示不自动清理（仍可用 jiaoag admin prune 手动跑）。
	RetentionDays int `yaml:"retention_days"`
}

// Agent 是自主循环的执行约束。
type Agent struct {
	// MaxRounds 是单任务最多轮数；0 表示不限制，留空用默认值 24。
	MaxRounds             *int `yaml:"max_rounds"`
	CommandTimeoutSeconds int  `yaml:"command_timeout_seconds"`
	// ContextBudgetTokens 是上下文预算（估算 token 数），超出的最旧轮次会被
	// 丢弃。估算见 internal/agent/tokens.go：按字符类别加权，并用供应商回报的
	// 实际 prompt_tokens 在线校准。
	ContextBudgetTokens int `yaml:"context_budget_tokens"`
	// ContextBudgetChars 是 v2 早期的预算写法，保留兼容：未配置
	// context_budget_tokens 时按 2 字符/token 折算，两个都配置以 token 为准。
	ContextBudgetChars int `yaml:"context_budget_chars"`
	// ContextCompact 控制上下文压缩：auto（默认）超出预算 80% 时把最旧轮次
	// 压成摘要并保留最近 2 轮；off 关闭，只做丢弃。
	ContextCompact string `yaml:"context_compact"`
	// MaxConcurrentTasks 是跨会话同时执行的任务数上限；0 表示不限。
	MaxConcurrentTasks int `yaml:"max_concurrent_tasks"`
	// MaxQueueDepth 是单会话排队任务数上限；0 表示不限。
	MaxQueueDepth int `yaml:"max_queue_depth"`
	// ResumeQueued 控制服务端重启后是否继续执行排队中的任务。
	// 默认开启；执行中/等审批的任务仍按失败收尾，不会自动重跑。
	ResumeQueued *bool `yaml:"resume_queued"`
	// ApprovalTTL 是 allow_session 授权的有效期（如 12h、30m），默认 12h。
	// 授权落库、跨重启生效，但过期后同一操作会重新询问。
	ApprovalTTL string `yaml:"approval_ttl"`
	// Memory 控制跨会话项目记忆：auto（默认）注入工作区 MEMORY.md 并注册
	// remember 工具；off 关闭，既不注入也不提供写入工具。
	Memory string `yaml:"memory"`
	// Skills 控制技能包：auto（默认）把索引注入系统提示并注册 skill 工具，
	// 正文按需加载；off 关闭。
	Skills string `yaml:"skills"`
	// SkillsDirs 是技能包目录；留空用 DefaultSkillsDir。`~` 会在启动时展开，
	// 相对路径按会话工作区根解析。
	SkillsDirs []string `yaml:"skills_dirs"`
	// WriteApproval 控制文件写入要不要人工看 diff：workspace（默认）在工作区
	// 与临时目录内直接落盘，敏感路径与工作区之外仍审批；always 每次都审批；
	// off 从不审批。
	WriteApproval string `yaml:"write_approval"`
}

// WriteApprovalMode 返回生效的写入审批模式；未配置时按 workspace 处理。
func (a Agent) WriteApprovalMode() string {
	if a.WriteApproval == "" {
		return WriteApprovalWorkspace
	}
	return a.WriteApproval
}

// MemoryEnabled 报告是否启用跨会话项目记忆；未配置时默认开启。
func (a Agent) MemoryEnabled() bool { return a.Memory != MemoryOff }

// SkillDirsOrDefault 返回技能包目录；未配置时用 DefaultSkillsDir。
func (a Agent) SkillDirsOrDefault() []string {
	if len(a.SkillsDirs) == 0 {
		return []string{DefaultSkillsDir}
	}
	return a.SkillsDirs
}

// SkillDirsFor 返回生效的技能目录：skills 为 off 时为空，连 /skill 面板也不列。
func (a Agent) SkillDirsFor() []string {
	if a.Skills == SkillOff {
		return nil
	}
	return a.SkillDirsOrDefault()
}

// ApprovalTTLDuration 把 agent.approval_ttl 解析成时长；配置已在 Validate
// 阶段校验过，这里解析失败时退回默认值，避免把无效值传成 0。
func (a Agent) ApprovalTTLDuration() time.Duration {
	if ttl, err := time.ParseDuration(a.ApprovalTTL); err == nil && ttl > 0 {
		return ttl
	}
	fallback, _ := time.ParseDuration(DefaultApprovalTTL)
	return fallback
}

// ResumeQueuedEnabled 报告重启后是否续跑排队任务；未配置时默认开启。
func (a Agent) ResumeQueuedEnabled() bool {
	return a.ResumeQueued == nil || *a.ResumeQueued
}

// DefaultContextBudgetTokens 与 agent.DefaultContextBudget 保持一致（估算 token）。
const DefaultContextBudgetTokens = 32000

// DefaultContextBudgetChars 是旧的字符预算默认值，只在兼容路径上使用。
const DefaultContextBudgetChars = 60000

// charsPerToken 是旧配置折算 token 时用的比例：中文约 1 字/token、英文约
// 4 字符/token，取中间值，具体偏差交给运行时校准吸收。
const charsPerToken = 2

// ContextBudgetTokenValue 返回实际生效的 token 预算。未配置 token 预算时把
// 旧的字符预算按 charsPerToken 折算；两者都没配则用默认值。
func (a Agent) ContextBudgetTokenValue() int {
	if a.ContextBudgetTokens > 0 {
		return a.ContextBudgetTokens
	}
	if a.ContextBudgetChars > 0 {
		return a.ContextBudgetChars / charsPerToken
	}
	return DefaultContextBudgetTokens
}

// ContextCompactAuto 是上下文压缩的默认模式。
const ContextCompactAuto = "auto"

// MemoryAuto 是跨会话记忆的默认模式；MemoryOff 关闭注入与 remember 工具。
const (
	MemoryAuto = "auto"
	MemoryOff  = "off"
)

// SkillAuto 是技能包的默认模式；SkillOff 关闭索引注入与 skill 工具。
const (
	SkillAuto        = "auto"
	SkillOff         = "off"
	DefaultSkillsDir = "~/.agents/skills"
)

// 写入审批模式。workspace 是默认值：工作区与临时目录内直接落盘，其余仍审批。
const (
	WriteApprovalWorkspace = "workspace"
	WriteApprovalAlways    = "always"
	WriteApprovalOff       = "off"
)

// DefaultMaxRounds 是未配置 agent.max_rounds 时的轮数上限。
const DefaultMaxRounds = 24

// DefaultApprovalTTL 是未配置 agent.approval_ttl 时 allow_session 授权的有效期。
const DefaultApprovalTTL = "12h"

// MaxRoundsValue 返回生效的轮数上限；0 表示不限制。
func (a Agent) MaxRoundsValue() int {
	if a.MaxRounds == nil {
		return DefaultMaxRounds
	}
	return *a.MaxRounds
}

// DefaultMaxConcurrentTasks 是跨会话同时执行的任务数默认上限。
const DefaultMaxConcurrentTasks = 4

// DefaultMaxQueueDepth 是单会话排队任务数的默认上限。
const DefaultMaxQueueDepth = 16

// Provider 描述一家模型供应商。
type Provider struct {
	Name    string `yaml:"name"`
	Type    string `yaml:"type"` // openai | anthropic
	BaseURL string `yaml:"base_url"`
	Model   string `yaml:"model"`
	// Models 是 /models 的候选列表。非空时直接展示它，不再请求供应商的
	// /models 接口；适合网关不实现列表、或只想暴露少数模型的场景。
	Models []string `yaml:"models"`
	// APIKey 是单 key 写法，保留兼容。APIKeys 非空时优先用列表。
	APIKey Secret `yaml:"api_key"`
	// APIKeys 是同一供应商的多把 key：请求轮询取用，遇到鉴权 / 额度 /
	// 限流失败时把该 key 冷却一段时间并换下一把。元素写法与 api_key 相同
	// （明文 / $ENV_NAME / file:/path）。
	APIKeys []Secret `yaml:"api_keys"`

	// TimeoutSeconds 与 MaxRetries 用指针区分「未配置」与「显式 0」：
	// 未配置走默认值，显式 0 表示不重试（合法），所以不能让零值等价于缺省。
	TimeoutSeconds *int `yaml:"timeout_seconds"`
	MaxRetries     *int `yaml:"max_retries"`

	// Pricing 是每百万 token 的单价（美元）。它只用于界面估算花费，不参与
	// 路由或限额；不填则不显示花费——猜一个数字比不显示更糟。
	Pricing Pricing `yaml:"pricing"`

	// RPM 是每分钟请求数上限；0 表示不限。超出的请求会等待而不是失败，
	// 避免把 429 的重试放大成雪崩。
	RPM int `yaml:"rpm"`
	// TPM 是每分钟 token 数上限（输入+输出估算）；0 表示不限。
	TPM int `yaml:"tpm"`

	// PromptCache 控制 Anthropic 的 cache_control 断点（system + 工具定义）。
	// 未配置视为开启；代理网关拒收未知字段时设为 false。
	// OpenAI 兼容协议的前缀缓存由服务端自动完成，这个开关对它没有影响。
	PromptCache *bool `yaml:"prompt_cache"`
}

// Pricing 是模型计费单价，单位是美元 / 百万 token。
//
// 不同供应商、甚至同一供应商的不同模型价格差一个数量级，所以按 provider
// 配置；网关的免费额度就填 0（界面显示 $0.00 而不是隐藏，代表"确实不花钱"）。
type Pricing struct {
	// InputPerMTok 是输入（prompt）token 单价。
	InputPerMTok float64 `yaml:"input_per_mtok"`
	// OutputPerMTok 是输出（completion）token 单价。
	OutputPerMTok float64 `yaml:"output_per_mtok"`
}

// Configured 报告是否配了价格：两者都为 0 视为未配置。
func (p Pricing) Configured() bool {
	return p.InputPerMTok != 0 || p.OutputPerMTok != 0
}

// PromptCacheEnabled 报告是否发送 Anthropic 的 cache_control 断点。
func (p Provider) PromptCacheEnabled() bool {
	return p.PromptCache == nil || *p.PromptCache
}

// 供应商调用的默认约束。
const (
	DefaultProviderTimeoutSeconds = 120
	DefaultProviderMaxRetries     = 2
)

// Timeout 返回单次尝试的首块超时，未配置时用默认值。
func (p Provider) Timeout() time.Duration {
	seconds := DefaultProviderTimeoutSeconds
	if p.TimeoutSeconds != nil {
		seconds = *p.TimeoutSeconds
	}
	return time.Duration(seconds) * time.Second
}

// Retries 返回重试次数（不含第一次），未配置时用默认值。
func (p Provider) Retries() int {
	if p.MaxRetries != nil {
		return *p.MaxRetries
	}
	return DefaultProviderMaxRetries
}

// Secret 是一段延迟解析的敏感值。实现 String 以避免被日志或 %v 打印出明文。
type Secret string

// String 永远不返回明文。
func (s Secret) String() string { return "<已隐藏>" }

// Resolve 把三种写法解析成真实值。
func (s Secret) Resolve() (string, error) {
	raw := strings.TrimSpace(string(s))
	switch {
	case raw == "":
		return "", errors.New("未配置")
	case strings.HasPrefix(raw, "$"):
		name := strings.TrimPrefix(raw, "$")
		if name == "" {
			return "", errors.New("环境变量名为空")
		}
		v, ok := os.LookupEnv(name)
		if !ok || v == "" {
			return "", fmt.Errorf("环境变量 %s 未设置", name)
		}
		return v, nil
	case strings.HasPrefix(raw, "file:"):
		p, err := ExpandHome(strings.TrimPrefix(raw, "file:"))
		if err != nil {
			return "", err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return "", fmt.Errorf("读取密钥文件 %s 失败: %w", p, err)
		}
		v := strings.TrimSpace(string(b))
		if v == "" {
			return "", fmt.Errorf("密钥文件 %s 为空", p)
		}
		return v, nil
	default:
		return raw, nil
	}
}

// ExpandHome 展开开头的 ~。
func ExpandHome(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("无法确定用户主目录: %w", err)
	}
	if p == "~" {
		return home, nil
	}
	return filepath.Join(home, p[2:]), nil
}

// ConfigDir 返回配置目录，遵循 XDG_CONFIG_HOME。
func ConfigDir() string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, AppName)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "." + AppName
	}
	return filepath.Join(home, ".config", AppName)
}

// DataDir 返回数据目录，遵循 XDG_DATA_HOME。
func DataDir() string {
	if x := os.Getenv("XDG_DATA_HOME"); x != "" {
		return filepath.Join(x, AppName)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "." + AppName
	}
	return filepath.Join(home, ".local", "share", AppName)
}

// DefaultPath 返回默认配置文件路径。
func DefaultPath() string { return filepath.Join(ConfigDir(), "config.yaml") }

// Load 读取并解析配置，但不校验内容——服务端与客户端校验的字段不同。
func Load(path string) (*Config, error) {
	if path == "" {
		path = DefaultPath()
	}
	p, err := ExpandHome(path)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("配置文件不存在：%s\n先运行 `jiaoag serve -init` 生成样例，再按注释填写", p)
		}
		return nil, fmt.Errorf("读取配置 %s 失败: %w", p, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(b, &cfg); err != nil {
		return nil, fmt.Errorf("解析配置 %s 失败: %w", p, err)
	}
	cfg.applyDefaults()
	return &cfg, nil
}

func (c *Config) applyDefaults() {
	if c.Server.Listen == "" {
		c.Server.Listen = "127.0.0.1:8787"
	}
	if c.Storage.DBPath == "" {
		c.Storage.DBPath = filepath.Join(DataDir(), "jiaoag.db")
	}
	if c.Storage.OutputDir == "" {
		c.Storage.OutputDir = filepath.Join(DataDir(), "outputs")
	}
	if c.Agent.MaxRounds == nil {
		rounds := DefaultMaxRounds
		c.Agent.MaxRounds = &rounds
	}
	if c.Agent.CommandTimeoutSeconds <= 0 {
		c.Agent.CommandTimeoutSeconds = 120
	}
	if c.Agent.ContextBudgetTokens <= 0 && c.Agent.ContextBudgetChars <= 0 {
		c.Agent.ContextBudgetTokens = DefaultContextBudgetTokens
	}
	if c.Agent.ContextCompact == "" {
		c.Agent.ContextCompact = ContextCompactAuto
	}
	// 0 表示「用默认值」，不提供真正的无限；确需放开就填一个很大的数。
	if c.Agent.MaxConcurrentTasks <= 0 {
		c.Agent.MaxConcurrentTasks = DefaultMaxConcurrentTasks
	}
	if c.Agent.MaxQueueDepth <= 0 {
		c.Agent.MaxQueueDepth = DefaultMaxQueueDepth
	}
	if c.Agent.ResumeQueued == nil {
		enabled := true
		c.Agent.ResumeQueued = &enabled
	}
	if c.Agent.ApprovalTTL == "" {
		c.Agent.ApprovalTTL = DefaultApprovalTTL
	}
	if c.Agent.Memory == "" {
		c.Agent.Memory = MemoryAuto
	}
	if c.Agent.Skills == "" {
		c.Agent.Skills = SkillAuto
	}
	if c.Agent.WriteApproval == "" {
		c.Agent.WriteApproval = WriteApprovalWorkspace
	}
	if c.Project.Mode == "" {
		c.Project.Mode = ProjectAsk
	}
	for i, dir := range c.Agent.SkillsDirs {
		// 技能目录允许 ~，展开后再落进运行时；相对路径保持原样，
		// 由各会话按自己的工作区根解析。
		if expanded, err := ExpandHome(strings.TrimSpace(dir)); err == nil {
			c.Agent.SkillsDirs[i] = expanded
		}
	}
	if c.Policy.Dir == "" {
		c.Policy.Dir = filepath.Join(ConfigDir(), "policy.d")
	}
	if c.Exec.Backend == "" {
		c.Exec.Backend = DefaultExecBackend
	}
	if c.Exec.TimeoutSeconds <= 0 {
		c.Exec.TimeoutSeconds = c.Agent.CommandTimeoutSeconds
	}
	if c.Exec.EventLimit <= 0 {
		c.Exec.EventLimit = DefaultEventLimit
	}
	if c.Exec.LogLimit <= 0 {
		c.Exec.LogLimit = DefaultExecLogLimit
	}
	for i := range c.Plugins.Servers {
		s := &c.Plugins.Servers[i]
		if s.TimeoutSeconds <= 0 {
			s.TimeoutSeconds = 60
		}
	}
	for i := range c.Notify.Webhooks {
		if c.Notify.Webhooks[i].TimeoutSeconds <= 0 {
			c.Notify.Webhooks[i].TimeoutSeconds = 10
		}
	}
	for i := range c.MCP.Servers {
		s := &c.MCP.Servers[i]
		if s.TimeoutSeconds <= 0 {
			s.TimeoutSeconds = 60
		}
		if s.Trust == "" {
			s.Trust = "allow"
		}
	}
}

// validatePlugins 校验插件配置。名字进工具名与审计，非法名必须启动即挡。
func (c *Config) validatePlugins() error {
	seen := make(map[string]bool, len(c.Plugins.Servers))
	for i, s := range c.Plugins.Servers {
		prefix := fmt.Sprintf("plugins.servers[%d]", i)
		if s.Name == "" {
			return fmt.Errorf("%s.name 不能为空", prefix)
		}
		if !validMCPName(s.Name) {
			return fmt.Errorf("%s.name 只允许字母、数字、'_'、'-'，当前为 %q", prefix, s.Name)
		}
		if len(s.Name) > 32 {
			return fmt.Errorf("%s.name 超过 32 字节", prefix)
		}
		if seen[s.Name] {
			return fmt.Errorf("%s.name 重复：%s", prefix, s.Name)
		}
		seen[s.Name] = true
		if strings.TrimSpace(s.Command) == "" {
			return fmt.Errorf("%s.command 不能为空", prefix)
		}
		if s.TimeoutSeconds < 0 || s.TimeoutSeconds > 600 {
			return fmt.Errorf("%s.timeout_s 必须在 0-600 之间", prefix)
		}
		if s.Dir != "" {
			if _, err := ExpandHome(s.Dir); err != nil {
				return fmt.Errorf("%s.dir: %w", prefix, err)
			}
		}
	}
	return nil
}

// validateMCP 校验外部工具配置。工具名会进入系统提示与审计，非法名必须
// 在启动时挡住，而不是等到模型调用时才失败。
func (c *Config) validateMCP() error {
	seen := make(map[string]bool, len(c.MCP.Servers))
	for i, s := range c.MCP.Servers {
		prefix := fmt.Sprintf("mcp.servers[%d]", i)
		if s.Name == "" {
			return fmt.Errorf("%s.name 不能为空", prefix)
		}
		if !validMCPName(s.Name) {
			return fmt.Errorf("%s.name 只允许字母、数字、'_'、'-'，当前为 %q", prefix, s.Name)
		}
		if seen[s.Name] {
			return fmt.Errorf("%s.name 重复：%s", prefix, s.Name)
		}
		seen[s.Name] = true
		if s.Command == "" {
			return fmt.Errorf("%s.command 不能为空", prefix)
		}
		switch s.Trust {
		case "ask", "allow":
		default:
			return fmt.Errorf("%s.trust 必须是 ask 或 allow，当前为 %q", prefix, s.Trust)
		}
		if s.TimeoutSeconds < 0 || s.TimeoutSeconds > 600 {
			return fmt.Errorf("%s.timeout_s 必须在 0–600 之间，当前为 %d", prefix, s.TimeoutSeconds)
		}
		for _, list := range []struct {
			key   string
			items []string
		}{
			{"include", s.Tools.Include},
			{"exclude", s.Tools.Exclude},
		} {
			for j, name := range list.items {
				if strings.TrimSpace(name) == "" {
					return fmt.Errorf("%s.tools.%s[%d] 不能为空", prefix, list.key, j)
				}
			}
		}
		if s.Dir != "" {
			if _, err := ExpandHome(s.Dir); err != nil {
				return fmt.Errorf("%s.dir: %w", prefix, err)
			}
		}
	}
	return nil
}

func validMCPName(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// ValidateServer 校验服务端启动所需的全部字段。
// validateNotify 校验 webhook 配置。URL 只接受 http/https：其它 scheme 要么
// 需要额外依赖（如 mailto），要么会让配置看起来生效但其实发不出去。
// validateIM 校验飞书机器人配置：启用时必须齐全，密钥必须可解析。
//
// 只配一半不放过：机器人连不上只会安静地不发消息，配置错误应该在启动时暴露。
func (c *Config) validateIM() error {
	if err := c.validateFeishu(); err != nil {
		return err
	}
	if err := c.validateDingTalk(); err != nil {
		return err
	}
	return c.validateWeCom()
}

// validateDingTalk 校验钉钉机器人：启用时五个字段都要齐。
func (c *Config) validateDingTalk() error {
	d := c.IM.DingTalk
	if !d.IsEnabled() {
		return nil
	}
	for field, value := range map[string]string{
		"client_id":       d.ClientID,
		"robot_code":      d.RobotCode,
		"conversation_id": d.ConversationID,
	} {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("im.dingtalk.%s 不能为空（已启用钉钉审批）", field)
		}
	}
	if d.ClientSecret == "" {
		return errors.New("im.dingtalk.client_secret 不能为空（已启用钉钉审批）")
	}
	if _, err := d.ClientSecret.Resolve(); err != nil {
		return fmt.Errorf("im.dingtalk.client_secret: %w（支持明文 / $ENV_NAME / file:/path）", err)
	}
	for i, id := range d.AllowedStaffIDs {
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("im.dingtalk.allowed_staff_ids[%d] 不能为空", i)
		}
	}
	return nil
}

// validateWeCom 校验企业微信智能机器人。
func (c *Config) validateWeCom() error {
	w := c.IM.WeCom
	if !w.IsEnabled() {
		return nil
	}
	if strings.TrimSpace(w.BotID) == "" {
		return errors.New("im.wecom.bot_id 不能为空（已启用企业微信审批）")
	}
	if strings.TrimSpace(w.ChatID) == "" {
		return errors.New("im.wecom.chat_id 不能为空（已启用企业微信审批）")
	}
	if w.Secret == "" {
		return errors.New("im.wecom.secret 不能为空（已启用企业微信审批）")
	}
	if _, err := w.Secret.Resolve(); err != nil {
		return fmt.Errorf("im.wecom.secret: %w（支持明文 / $ENV_NAME / file:/path）", err)
	}
	for i, id := range w.AllowedUsers {
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("im.wecom.allowed_users[%d] 不能为空", i)
		}
	}
	return nil
}

// validateFeishu 校验飞书机器人：启用时必须齐全，密钥必须可解析。
func (c *Config) validateFeishu() error {
	f := c.IM.Feishu
	if !f.IsEnabled() {
		return nil
	}
	if strings.TrimSpace(f.AppID) == "" {
		return errors.New("im.feishu.app_id 不能为空（已启用飞书审批）")
	}
	if strings.TrimSpace(f.ChatID) == "" {
		return errors.New("im.feishu.chat_id 不能为空（已启用飞书审批）")
	}
	if f.AppSecret == "" {
		return errors.New("im.feishu.app_secret 不能为空（已启用飞书审批）")
	}
	if _, err := f.AppSecret.Resolve(); err != nil {
		return fmt.Errorf("im.feishu.app_secret: %w（支持明文 / $ENV_NAME / file:/path）", err)
	}
	for i, id := range f.AllowedUsers {
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("im.feishu.allowed_users[%d] 不能为空", i)
		}
	}
	if d := strings.TrimSpace(f.Domain); d != "" {
		u, err := url.Parse(d)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("im.feishu.domain 必须是完整地址，例如 https://open.larksuite.com，当前为 %q", d)
		}
	}
	return nil
}

func (c *Config) validateNotify() error {
	known := make(map[string]bool, 4)
	for _, k := range notifypkg.Kinds() {
		known[string(k)] = true
	}
	seen := make(map[string]bool, len(c.Notify.Webhooks))
	for i, w := range c.Notify.Webhooks {
		prefix := fmt.Sprintf("notify.webhooks[%d]", i)
		if !validMCPName(w.Name) {
			return fmt.Errorf("%s.name %q 不合法：只允许字母、数字、下划线与短横线，长度 1–32", prefix, w.Name)
		}
		if seen[w.Name] {
			return fmt.Errorf("%s.name 重复：%s", prefix, w.Name)
		}
		seen[w.Name] = true
		u, err := url.Parse(strings.TrimSpace(w.URL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("%s.url 必须是 http(s) 地址，当前为 %q", prefix, w.URL)
		}
		if w.Secret != "" {
			if _, err := w.Secret.Resolve(); err != nil {
				return fmt.Errorf("%s.secret: %w（支持明文 / $ENV_NAME / file:/path）", prefix, err)
			}
		}
		for j, e := range w.Events {
			if !known[strings.TrimSpace(e)] {
				return fmt.Errorf("%s.events[%d] 只支持 approval / completed / failed / canceled，当前为 %q", prefix, j, e)
			}
		}
		if v := strings.TrimSpace(w.MinSeverity); v != "" && v != string(notifypkg.SeverityInfo) && v != string(notifypkg.SeverityCritical) {
			return fmt.Errorf("%s.min_severity 只支持 info / critical，当前为 %q", prefix, w.MinSeverity)
		}
		if w.TimeoutSeconds < 1 || w.TimeoutSeconds > 60 {
			return fmt.Errorf("%s.timeout_s 必须在 1–60 之间，当前为 %d", prefix, w.TimeoutSeconds)
		}
	}
	return nil
}

func (c *Config) ValidateServer() error {
	if err := c.validateCommon(); err != nil {
		return err
	}
	if err := c.validateMCP(); err != nil {
		return err
	}
	if err := c.validatePlugins(); err != nil {
		return err
	}
	if err := c.validateNotify(); err != nil {
		return err
	}
	if err := c.validateIM(); err != nil {
		return err
	}
	if len(c.Providers) == 0 {
		return errors.New("至少需要一个 providers 条目")
	}
	seen := make(map[string]bool, len(c.Providers))
	for i, p := range c.Providers {
		prefix := fmt.Sprintf("providers[%d]", i)
		if p.Name == "" {
			return fmt.Errorf("%s.name 不能为空", prefix)
		}
		if seen[p.Name] {
			return fmt.Errorf("%s.name 重复：%s", prefix, p.Name)
		}
		seen[p.Name] = true
		switch p.Type {
		case "openai", "anthropic":
		default:
			return fmt.Errorf("%s.type 必须是 openai 或 anthropic，当前为 %q", prefix, p.Type)
		}
		if p.BaseURL == "" {
			return fmt.Errorf("%s.base_url 不能为空", prefix)
		}
		if p.Pricing.InputPerMTok < 0 || p.Pricing.OutputPerMTok < 0 {
			return fmt.Errorf("%s.pricing 不能为负数", prefix)
		}
		if p.Model == "" {
			return fmt.Errorf("%s.model 不能为空", prefix)
		}
		if _, err := p.APIKey.Resolve(); p.APIKey != "" && err != nil {
			return fmt.Errorf("%s.api_key: %w（支持明文 / $ENV_NAME / file:/path）", prefix, err)
		}
		if len(p.APIKeys) == 0 && p.APIKey == "" {
			return fmt.Errorf("%s.api_key 或 api_keys 至少要配置一个", prefix)
		}
		for j, key := range p.APIKeys {
			if _, err := key.Resolve(); err != nil {
				return fmt.Errorf("%s.api_keys[%d]: %w（支持明文 / $ENV_NAME / file:/path）", prefix, j, err)
			}
		}
		if p.TimeoutSeconds != nil && *p.TimeoutSeconds <= 0 {
			return fmt.Errorf("%s.timeout_seconds 必须大于 0，当前为 %d", prefix, *p.TimeoutSeconds)
		}
		if p.MaxRetries != nil && *p.MaxRetries < 0 {
			return fmt.Errorf("%s.max_retries 不能为负数，当前为 %d", prefix, *p.MaxRetries)
		}
	}
	return nil
}

// ValidateClient 只校验客户端连接所需字段：客户端不需要 provider 的密钥。
func (c *Config) ValidateClient() error {
	if err := c.validateCommon(); err != nil {
		return err
	}
	token, err := c.Server.ClientToken()
	if err != nil {
		return fmt.Errorf("server.token: %w", err)
	}
	if _, err := token.Resolve(); err != nil {
		return fmt.Errorf("server.token: %w（支持明文 / $ENV_NAME / file:/path）", err)
	}
	return nil
}

// validateTokens 校验 token 与 tokens 的形状，并逐个解析取值。
// 启动时的解析失败要立刻报错，否则服务端会带着一个永远认证不上的令牌起来。
// validatePolicyFeed 校验签名规则 feed 的配置。
//
// url 与 keys 要么都不配（不用 feed），要么都配：只配一半会让「我以为有签名
// 保护」变成静默落空，比完全不用 feed 更危险。
func (c *Config) validatePolicyFeed() error {
	url := strings.TrimSpace(c.Policy.Feed.URL)
	configured := 0
	for i, key := range c.Policy.Feed.Keys {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("policy.feed.keys[%d] 不能为空", i)
		}
		configured++
	}
	if url == "" && configured == 0 {
		return nil
	}
	if url == "" {
		return errors.New("policy.feed.url 不能为空（已配置公钥）")
	}
	if configured == 0 {
		return errors.New("policy.feed.keys 至少要配置一个公钥（已配置 url）")
	}
	if _, err := policyfeed.ParseKeys(c.Policy.Feed.Keys); err != nil {
		return fmt.Errorf("policy.feed.keys: %w", err)
	}
	return nil
}

// FeedKeys 返回解析后的 feed 公钥；未配置时返回 nil。
func (c *Config) FeedKeys() (policyfeed.Keys, error) {
	if len(c.Policy.Feed.Keys) == 0 {
		return nil, nil
	}
	return policyfeed.ParseKeys(c.Policy.Feed.Keys)
}

func (c *Config) validateTokens() error {
	seen := make(map[string]bool, len(c.Server.Tokens)+1)
	total := 0
	if c.Server.Token != "" {
		if _, err := c.Server.Token.Resolve(); err != nil {
			return fmt.Errorf("server.token: %w（支持明文 / $ENV_NAME / file:/path）", err)
		}
		seen["default"] = true
		total++
	}
	for i, t := range c.Server.Tokens {
		prefix := fmt.Sprintf("server.tokens[%d]", i)
		name := strings.TrimSpace(t.Name)
		if name == "" {
			return fmt.Errorf("%s.name 不能为空", prefix)
		}
		if len(name) > 32 {
			return fmt.Errorf("%s.name 过长（最多 32 个字符）：%s", prefix, name)
		}
		for _, r := range name {
			ok := r == '_' || r == '-' || r == '.' ||
				(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
			if !ok {
				return fmt.Errorf("%s.name 只能包含字母、数字、_ - .，当前为 %q", prefix, name)
			}
		}
		if seen[name] {
			return fmt.Errorf("%s.name 重复：%s", prefix, name)
		}
		seen[name] = true
		if _, err := t.Value.Resolve(); err != nil {
			return fmt.Errorf("%s.value: %w（支持明文 / $ENV_NAME / file:/path）", prefix, err)
		}
		switch strings.TrimSpace(t.Role) {
		case "", RoleAdmin, RoleMember, RoleViewer:
		default:
			return fmt.Errorf("%s.role 只能是 admin / member / viewer，当前为 %q", prefix, t.Role)
		}
		total++
	}
	if total == 0 {
		return errors.New("server.token 或 server.tokens 至少要配置一个")
	}
	return nil
}

func (c *Config) validateCommon() error {
	if c.Server.Listen == "" {
		return errors.New("server.listen 不能为空")
	}
	if err := c.validateTLS(); err != nil {
		return err
	}
	if err := c.validateApprovalLinks(); err != nil {
		return err
	}
	if c.Server.TokenRateLimit != nil && *c.Server.TokenRateLimit < 0 {
		return fmt.Errorf("server.token_rate_limit 不能为负数（0 表示不限），当前为 %d", *c.Server.TokenRateLimit)
	}
	if c.Agent.ContextBudgetTokens > 0 && c.Agent.ContextBudgetTokens < 1000 {
		return fmt.Errorf("agent.context_budget_tokens 必须为 0 或大于 1000，当前为 %d", c.Agent.ContextBudgetTokens)
	}
	if c.Agent.ContextBudgetChars > 0 && c.Agent.ContextBudgetChars <= 1000 {
		return fmt.Errorf("agent.context_budget_chars 必须大于 1000，当前为 %d", c.Agent.ContextBudgetChars)
	}
	switch c.Agent.ContextCompact {
	case "", ContextCompactAuto, "off":
	default:
		return fmt.Errorf("agent.context_compact 只支持 %q 或 %q，当前为 %q", ContextCompactAuto, "off", c.Agent.ContextCompact)
	}
	switch c.Agent.Memory {
	case "", MemoryAuto, MemoryOff:
	default:
		return fmt.Errorf("agent.memory 只支持 %q 或 %q，当前为 %q", MemoryAuto, MemoryOff, c.Agent.Memory)
	}
	// 空串表示「用默认值」：测试与嵌入式调用会直接构造 Config，不经过
	// applyDefaults，此时不该把缺省当成非法。
	if c.Agent.ApprovalTTL != "" {
		if ttl, err := time.ParseDuration(c.Agent.ApprovalTTL); err != nil || ttl <= 0 {
			return fmt.Errorf("agent.approval_ttl 必须是正的时长（如 12h、30m），当前为 %q", c.Agent.ApprovalTTL)
		}
	}
	switch c.Agent.Skills {
	case "", SkillAuto, SkillOff:
	default:
		return fmt.Errorf("agent.skills 只支持 %q 或 %q，当前为 %q", SkillAuto, SkillOff, c.Agent.Skills)
	}
	switch c.Agent.WriteApproval {
	case "", WriteApprovalWorkspace, WriteApprovalAlways, WriteApprovalOff:
	default:
		return fmt.Errorf("agent.write_approval 只支持 %q、%q 或 %q，当前为 %q",
			WriteApprovalWorkspace, WriteApprovalAlways, WriteApprovalOff, c.Agent.WriteApproval)
	}
	for i, dir := range c.Agent.SkillsDirs {
		if strings.TrimSpace(dir) == "" {
			return fmt.Errorf("agent.skills_dirs[%d] 不能为空", i)
		}
	}
	switch c.Project.Mode {
	case "", ProjectAsk, ProjectAuto, ProjectOff:
	default:
		return fmt.Errorf("project.mode 只支持 %q / %q / %q，当前为 %q", ProjectAsk, ProjectAuto, ProjectOff, c.Project.Mode)
	}
	if err := c.validateTokens(); err != nil {
		return err
	}
	if err := c.validatePolicyFeed(); err != nil {
		return err
	}
	if err := c.validateTeam(); err != nil {
		return err
	}
	for name, p := range map[string]string{"storage.db_path": c.Storage.DBPath, "storage.output_dir": c.Storage.OutputDir} {
		if p == "" {
			return fmt.Errorf("%s 不能为空", name)
		}
	}
	// 配置里的 ~ 必须在启动时展开：否则相对当前目录会建出一个字面量
	// 「~」目录，数据库看着像丢了，其实落在启动目录下。
	if p, err := ExpandHome(c.Storage.DBPath); err != nil {
		return fmt.Errorf("storage.db_path: %w", err)
	} else {
		c.Storage.DBPath = p
	}
	if p, err := ExpandHome(c.Storage.OutputDir); err != nil {
		return fmt.Errorf("storage.output_dir: %w", err)
	} else {
		c.Storage.OutputDir = p
	}
	if c.Storage.RetentionDays < 0 {
		return fmt.Errorf("storage.retention_days 不能为负数（0 表示不自动清理），当前为 %d", c.Storage.RetentionDays)
	}
	if c.Agent.MaxRounds != nil && *c.Agent.MaxRounds < 0 {
		return fmt.Errorf("agent.max_rounds 不能为负数（0 表示不限制），当前为 %d", *c.Agent.MaxRounds)
	}
	switch c.Exec.Backend {
	case DefaultExecBackend, SandboxExecBackend:
	default:
		return fmt.Errorf("exec.backend 只支持 %q 或 %q，当前为 %q", DefaultExecBackend, SandboxExecBackend, c.Exec.Backend)
	}
	if c.Exec.TimeoutSeconds <= 0 || c.Exec.TimeoutSeconds > MaxExecTimeoutSeconds {
		return fmt.Errorf("exec.timeout_s 必须在 1-%d 之间，当前为 %d", MaxExecTimeoutSeconds, c.Exec.TimeoutSeconds)
	}
	if c.Exec.EventLimit < 1024 || c.Exec.EventLimit > MaxExecEventLimit {
		return fmt.Errorf("exec.event_limit 必须在 1024-%d 之间（不超过 8 KB 工具结果阈值），当前为 %d", MaxExecEventLimit, c.Exec.EventLimit)
	}
	if c.Exec.LogLimit < c.Exec.EventLimit {
		return fmt.Errorf("exec.log_limit(%d) 不能小于 exec.event_limit(%d)", c.Exec.LogLimit, c.Exec.EventLimit)
	}
	switch {
	case c.Exec.Limits.CPUSeconds < 0:
		return errors.New("exec.limits.cpu_seconds 不能为负")
	case c.Exec.Limits.MemoryMB < 0:
		return errors.New("exec.limits.memory_mb 不能为负")
	case c.Exec.Limits.MaxFiles < 0:
		return errors.New("exec.limits.max_files 不能为负")
	}
	if mb := c.Exec.Limits.MemoryMB; mb > 0 && mb < MinExecMemoryMB {
		return fmt.Errorf("exec.limits.memory_mb(%d) 太小，至少 %d", mb, MinExecMemoryMB)
	}
	// 负数没有意义：上限要么不设（0 走默认），要么是正数。
	if c.Agent.MaxConcurrentTasks < 0 {
		return errors.New("agent.max_concurrent_tasks 不能为负")
	}
	if c.Agent.MaxQueueDepth < 0 {
		return errors.New("agent.max_queue_depth 不能为负")
	}
	for _, p := range c.Providers {
		if p.RPM < 0 || p.TPM < 0 {
			return fmt.Errorf("providers[%s] 的 rpm/tpm 不能为负", p.Name)
		}
	}
	return nil
}

// Provider 按名字查找供应商。
func (c *Config) Provider(name string) (Provider, bool) {
	for _, p := range c.Providers {
		if p.Name == name {
			return p, true
		}
	}
	return Provider{}, false
}

// DefaultProvider 返回第一个供应商，作为未指定 provider 时的默认。
func (c *Config) DefaultProvider() (Provider, bool) {
	if len(c.Providers) == 0 {
		return Provider{}, false
	}
	return c.Providers[0], true
}

// WriteExample 把样例配置写到 path；已存在时不覆盖。
func WriteExample(path string) error {
	if path == "" {
		path = DefaultPath()
	}
	p, err := ExpandHome(path)
	if err != nil {
		return err
	}
	if _, err := os.Stat(p); err == nil {
		return fmt.Errorf("配置文件已存在，未覆盖：%s", p)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	if err := os.WriteFile(p, exampleYAML, 0o600); err != nil {
		return fmt.Errorf("写入样例配置失败: %w", err)
	}
	return nil
}

// validateTeam 校验团队资产目录：配置了就必须存在、是目录且可读，并把 ~ 展开
// 写回配置（与 storage 路径同一口径）。首次启动的配置校验失败即报错，不静默跳过。
func (c *Config) validateTeam() error {
	raw := strings.TrimSpace(c.Team.Dir)
	if raw == "" {
		c.Team.Dir = ""
		return nil
	}
	expanded, err := ExpandHome(raw)
	if err != nil {
		return fmt.Errorf("team.dir: %w", err)
	}
	info, err := os.Stat(expanded)
	if err != nil {
		return fmt.Errorf("team.dir 不存在或无法访问: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("team.dir 不是目录: %s", expanded)
	}
	f, err := os.Open(expanded)
	if err != nil {
		return fmt.Errorf("team.dir 无法读取: %w", err)
	}
	_ = f.Close()
	c.Team.Dir = expanded
	return nil
}
