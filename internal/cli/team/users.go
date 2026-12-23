package team

import (
	"context"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/kennethfan/jiaoag/internal/config"
	"github.com/kennethfan/jiaoag/internal/store"
)

// userRow 是 `team users` 的一行；绝不包含令牌值或哈希。
type userRow struct {
	Name     string `json:"name"`
	User     string `json:"user"`
	Role     string `json:"role"`
	ReadOnly bool   `json:"read_only"`
}

func runUsers(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("jiaoag team users", flag.ContinueOnError)
	help := func(w io.Writer) {
		subHelp(w, fs,
			"列出令牌绑定的用户与角色（以数据库为准，库为空时回退配置；不显示令牌值或哈希）。",
			[]string{"jiaoag team users [标志]"},
			[]string{"jiaoag team users", "jiaoag team users -format json"},
		)
	}
	cfgPath := fs.String("config", "", "配置文件路径（默认 ~/.config/jiaoag/config.yaml）")
	dbPathFlag := fs.String("db", "", "直接读取的数据库路径（默认取配置的 storage.db_path）")
	format := fs.String("format", "text", "输出格式：text | json")
	if code, ok := parse(fs, args, stdout, stderr, help); !ok {
		return code
	}
	if !checkFormat("users", *format, stderr) {
		return 2
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "jiaoag team users: %v\n", err)
		return 1
	}
	path, err := dbPath(cfg, *dbPathFlag)
	if err != nil {
		fmt.Fprintf(stderr, "jiaoag team users: %v\n", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := store.OpenReadOnly(ctx, path)
	if err != nil {
		fmt.Fprintf(stderr, "jiaoag team users: %v\n", err)
		return 1
	}
	defer db.Close()

	rows, err := db.ServerTokens(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "jiaoag team users: %v\n", err)
		return 1
	}

	out := make([]userRow, 0, len(rows))
	if len(rows) > 0 {
		// 与 server.ReloadTokens 同口径：库里有行就以库为准，只用未吊销行。
		for _, t := range rows {
			if t.Revoked {
				continue
			}
			role := strings.TrimSpace(t.Role)
			if role == "" {
				if t.ReadOnly {
					role = config.RoleViewer
				} else {
					role = config.RoleMember
				}
			}
			readOnly := t.ReadOnly || role == config.RoleViewer
			if readOnly {
				role = config.RoleViewer
			}
			out = append(out, userRow{
				Name:     t.Name,
				User:     strings.TrimSpace(t.User),
				Role:     role,
				ReadOnly: readOnly,
			})
		}
	} else {
		for _, t := range cfg.Server.AllTokens() {
			out = append(out, userRow{
				Name:     t.Name,
				User:     strings.TrimSpace(t.User),
				Role:     t.EffectiveRole(),
				ReadOnly: t.EffectiveReadOnly(),
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	if *format == "json" {
		if err := writeJSON(stdout, out); err != nil {
			fmt.Fprintf(stderr, "jiaoag team users: %v\n", err)
			return 1
		}
		return 0
	}
	if len(out) == 0 {
		fmt.Fprintln(stdout, "（没有有效令牌）")
		return 0
	}
	tw := newTable(stdout)
	fmt.Fprintln(tw, "令牌\t用户\t角色\t权限")
	for _, r := range out {
		perm := "读写"
		if r.ReadOnly {
			perm = "只读"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", dash(r.Name), dash(r.User), dash(r.Role), perm)
	}
	_ = tw.Flush()
	return 0
}
