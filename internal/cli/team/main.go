// Command jiaoag team 提供团队视角的只读 CLI：团队资产、令牌用户与共享会话。
//
// 它不拉起服务端：status 只读配置与团队目录；users/sessions 直接以只读方式
// 打开 SQLite（不建库、不跑迁移，库不存在时提示先启动一次 jiaoag）。
package team

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	helppkg "github.com/kennethfan/jiaoag/internal/cli/help"
)

// Main 是 `jiaoag team` 的入口。
func Main() {
	os.Exit(Run(os.Args[1:], os.Stdout, os.Stderr))
}

// Run 执行一次 team 子命令，返回进程退出码（0 成功，1 运行错误，2 用法错误）。
//
// 所有子命令都通过它进出：测试只观察输出与退出码，不依赖真实二进制。
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		writeHelp(stdout)
		return 0
	}
	switch args[0] {
	case "help", "-h", "--help":
		writeHelp(stdout)
		return 0
	case "status":
		return runStatus(args[1:], stdout, stderr)
	case "users":
		return runUsers(args[1:], stdout, stderr)
	case "sessions":
		return runSessions(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "jiaoag team: 未知子命令 %q\n\n", args[0])
		writeHelp(stderr)
		return 2
	}
}

func writeHelp(w io.Writer) {
	helppkg.Write(w, helppkg.Spec{
		Summary: "只读团队视图：团队资产、令牌用户与共享会话。",
		Usage: []string{
			"jiaoag team <子命令> [标志]",
		},
		Commands: []helppkg.Command{
			{Name: "status", Desc: "团队目录、资产摘要与当前令牌身份"},
			{Name: "users", Desc: "令牌绑定的用户与角色（不显示令牌）"},
			{Name: "sessions", Desc: "共享会话列表（只读）"},
		},
		Examples: []string{
			"jiaoag team status",
			"jiaoag team users",
			"jiaoag team sessions --shared",
			"jiaoag team sessions -all -format json",
		},
	})
}

// subHelp 写某个子命令的帮助：用法行 + Summary/Flags 说明。
func subHelp(w io.Writer, fs *flag.FlagSet, summary string, usage []string, examples []string) {
	helppkg.Write(w, helppkg.Spec{
		Summary:  summary,
		Usage:    usage,
		Flags:    fs,
		Examples: examples,
	})
}

// parse 解析子命令标志；返回值 ok=false 时调用方直接返回 code（帮助 0，错误 2）。
func parse(fs *flag.FlagSet, args []string, stdout, stderr io.Writer, help func(io.Writer)) (int, bool) {
	fs.SetOutput(stderr)
	fs.Usage = func() { help(stdout) }
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, false
		}
		return 2, false
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "jiaoag team %s: 多余的参数 %q\n", strings.TrimPrefix(fs.Name(), "jiaoag team "), fs.Arg(0))
		return 2, false
	}
	return 0, true
}

// checkFormat 校验输出格式；非法值属于用法错误（退出码 2）。
func checkFormat(name, format string, stderr io.Writer) bool {
	if format == "text" || format == "json" {
		return true
	}
	fmt.Fprintf(stderr, "jiaoag team %s: 未知输出格式 %q（text | json）\n", name, format)
	return false
}
