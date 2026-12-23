package team

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/kennethfan/jiaoag/internal/config"
	"github.com/kennethfan/jiaoag/internal/store"
)

// sessionRow 是 `team sessions` 的一行（只读视图，字段够定位共享会话）。
type sessionRow struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Owner     string `json:"owner"`
	Workspace string `json:"workspace"`
	Shared    bool   `json:"shared"`
	UpdatedAt int64  `json:"updated_at"`
}

func runSessions(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("jiaoag team sessions", flag.ContinueOnError)
	help := func(w io.Writer) {
		subHelp(w, fs,
			"列出共享会话（默认只看当前工作区；-all 跨工作区；-shared 仅共享会话）。",
			[]string{"jiaoag team sessions [标志]"},
			[]string{"jiaoag team sessions --shared", "jiaoag team sessions -all --shared -format json"},
		)
	}
	cfgPath := fs.String("config", "", "配置文件路径（默认 ~/.config/jiaoag/config.yaml）")
	dbPathFlag := fs.String("db", "", "直接读取的数据库路径（默认取配置的 storage.db_path）")
	workspace := fs.String("workspace", "", "按目录筛选（默认当前目录）")
	all := fs.Bool("all", false, "跨工作区列出全部会话")
	shared := fs.Bool("shared", false, "只列出共享会话")
	format := fs.String("format", "text", "输出格式：text | json")
	if code, ok := parse(fs, args, stdout, stderr, help); !ok {
		return code
	}
	if !checkFormat("sessions", *format, stderr) {
		return 2
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "jiaoag team sessions: %v\n", err)
		return 1
	}
	path, err := dbPath(cfg, *dbPathFlag)
	if err != nil {
		fmt.Fprintf(stderr, "jiaoag team sessions: %v\n", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := store.OpenReadOnly(ctx, path)
	if err != nil {
		fmt.Fprintf(stderr, "jiaoag team sessions: %v\n", err)
		return 1
	}
	defer db.Close()

	summaries, err := db.ListSessionSummaries(ctx, "")
	if err != nil {
		fmt.Fprintf(stderr, "jiaoag team sessions: %v\n", err)
		return 1
	}

	dir := *workspace
	if dir == "" && !*all {
		dir, err = os.Getwd()
		if err != nil {
			fmt.Fprintf(stderr, "jiaoag team sessions: %v\n", err)
			return 1
		}
	}
	want := ""
	if dir != "" && !*all {
		want = canonicalPath(dir)
	}

	out := make([]sessionRow, 0, len(summaries))
	for _, s := range summaries {
		if *shared && !s.Shared {
			continue
		}
		if want != "" && canonicalPath(s.Workspace) != want {
			continue
		}
		var updated int64
		if !s.UpdatedAt.IsZero() {
			updated = s.UpdatedAt.UnixMilli()
		}
		out = append(out, sessionRow{
			ID:        string(s.ID),
			Title:     s.Title,
			Owner:     s.Owner,
			Workspace: s.Workspace,
			Shared:    s.Shared,
			UpdatedAt: updated,
		})
	}

	if *format == "json" {
		if err := writeJSON(stdout, out); err != nil {
			fmt.Fprintf(stderr, "jiaoag team sessions: %v\n", err)
			return 1
		}
		return 0
	}
	if len(out) == 0 {
		if *shared {
			fmt.Fprintln(stdout, "（没有共享会话）")
		} else {
			fmt.Fprintln(stdout, "（没有会话）")
		}
		return 0
	}
	home := homeDir()
	tw := newTable(stdout)
	fmt.Fprintln(tw, "ID\t标题\t所有者\t工作区\t共享\t最后活动")
	for _, r := range out {
		title := r.Title
		if title == "" {
			title = "(未命名)"
		}
		sharedText := "否"
		if r.Shared {
			sharedText = "是"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			shortID(r.ID), title, dash(r.Owner), abbrevHome(r.Workspace, home), sharedText, when(r.UpdatedAt))
	}
	_ = tw.Flush()
	return 0
}
