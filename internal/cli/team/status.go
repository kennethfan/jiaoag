package team

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/kennethfan/jiaoag/internal/config"
	teampkg "github.com/kennethfan/jiaoag/internal/team"
)

// statusView 是 `team status -format json` 的结构。
//
// 未配置的字段保持零值/空串，方便脚本判断；digest 是完整摘要。
type statusView struct {
	TeamDir        string `json:"team_dir"`
	FallbackMemory string `json:"fallback_memory,omitempty"`
	Summary        string `json:"summary"`
	Prompts        int    `json:"prompts"`
	Skills         int    `json:"skills"`
	Memory         bool   `json:"memory"`
	Digest         string `json:"digest,omitempty"`
	Token          string `json:"token"`
	User           string `json:"user"`
	Role           string `json:"role"`
}

// identity 按现有 ClientToken 规则取「当前可写令牌」：先看 server.token
// （视作名为 default 的 admin 令牌），否则第一个非只读的 server.tokens 项。
func currentIdentity(cfg *config.Config) (token, user, role string) {
	if strings.TrimSpace(string(cfg.Server.Token)) != "" {
		return "default", "default", config.RoleAdmin
	}
	for _, t := range cfg.Server.Tokens {
		if t.EffectiveReadOnly() {
			continue
		}
		name := strings.TrimSpace(t.Name)
		if name == "" {
			name = "-"
		}
		return name, strings.TrimSpace(t.User), t.EffectiveRole()
	}
	return "", "", ""
}

func runStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("jiaoag team status", flag.ContinueOnError)
	help := func(w io.Writer) {
		subHelp(w, fs,
			"查看团队目录配置、资产摘要与当前令牌绑定的用户/角色（不开数据库）。",
			[]string{"jiaoag team status [标志]"},
			[]string{"jiaoag team status", "jiaoag team status -format json"},
		)
	}
	cfgPath := fs.String("config", "", "配置文件路径（默认 ~/.config/jiaoag/config.yaml）")
	format := fs.String("format", "text", "输出格式：text | json")
	if code, ok := parse(fs, args, stdout, stderr, help); !ok {
		return code
	}
	if !checkFormat("status", *format, stderr) {
		return 2
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "jiaoag team status: %v\n", err)
		return 1
	}

	view := statusView{}
	teamDir := strings.TrimSpace(cfg.Team.Dir)
	if teamDir != "" {
		if expanded, err := config.ExpandHome(teamDir); err == nil {
			teamDir = expanded
		}
		view.TeamDir = teamDir
		assets, err := teampkg.Discover(teamDir)
		if err != nil {
			fmt.Fprintf(stderr, "jiaoag team status: 读取团队目录告警：%v\n", err)
		}
		if assets != nil {
			view.Summary = assets.Summary()
			view.Prompts = len(assets.Prompts)
			view.Skills = len(assets.SkillNames())
			view.Memory = assets.Memory != ""
			view.Digest = assets.Digest
		}
	} else if cwd, err := os.Getwd(); err == nil {
		// 未配 team.dir 时探测项目内兜底记忆（与运行时装配/`/status` 同口径）。
		if text, exists, err := teampkg.ReadMemory(cwd, teampkg.ProjectMemoryRel); err == nil && exists {
			view.FallbackMemory = teampkg.ProjectMemoryRel
			view.Memory = true
			view.Summary = "记忆 1 份"
			_ = text
		}
	}

	view.Token, view.User, view.Role = currentIdentity(cfg)

	if *format == "json" {
		if err := writeJSON(stdout, view); err != nil {
			fmt.Fprintf(stderr, "jiaoag team status: %v\n", err)
			return 1
		}
		return 0
	}

	dirText := "未配置"
	if view.TeamDir != "" {
		dirText = abbrevHome(view.TeamDir, homeDir())
	}
	assetsText := "未配置"
	switch {
	case view.TeamDir != "" && view.Summary != "":
		assetsText = view.Summary
		if view.Digest != "" {
			assetsText += fmt.Sprintf("（摘要 %s）", shortID(view.Digest))
		}
	case view.TeamDir != "":
		assetsText = "暂无资产"
	case view.FallbackMemory != "":
		assetsText = fmt.Sprintf("%s（项目内兜底）：%s", view.FallbackMemory, view.Summary)
	}
	identityText := "未配置"
	if view.Token != "" {
		identityText = fmt.Sprintf("%s（用户 %s，角色 %s）", view.Token, dash(view.User), dash(view.Role))
	}
	writeKV(stdout, [][2]string{
		{"团队目录", dirText},
		{"团队资产", assetsText},
		{"当前令牌", identityText},
	})
	return 0
}

// dbPath 解析只读数据库路径：-db 优先，否则配置的 storage.db_path；两者都支持 `~`。
func dbPath(cfg *config.Config, flagValue string) (string, error) {
	path := strings.TrimSpace(flagValue)
	if path == "" {
		path = strings.TrimSpace(cfg.Storage.DBPath)
	}
	if path == "" {
		return "", fmt.Errorf("没有配置 storage.db_path")
	}
	return config.ExpandHome(path)
}
