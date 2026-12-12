// Package approval 计算「同类操作」的放行范围。
//
// 会话级放行（TUI 里的 `a`、网页与 IM 的 allow_session）原本按「工具 + 参数
// 原文」的哈希精确匹配，实际用起来等于没有：路径或参数一变就再问一次。这里
// 把一次调用归到「同类」：
//
//   - 写入：同一目录下的文件（敏感路径除外，见 safepath）；
//   - 命令：同一个程序 + 子命令（如 `go build`、`npm run build`）；
//     shell 形态、解释器、高风险子命令一律不归类，仍按精确匹配；
//   - 外部工具：整个工具（参数由外部进程定义，逐参数放行没有意义）。
//
// 键与标签都由这里决定，app（存/查）、agent（写进审批事件供界面显示）共用
// 同一份实现，避免「界面说放行一个目录、实际只放行一个文件」。
package approval

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/kennethfan/jiaoag/internal/perm"
	"github.com/kennethfan/jiaoag/internal/safepath"
)

// ScopePrefix 让放宽键与精确键（sha256 十六进制）自然区分，读库时一眼能看出
// 这条记录是「精确一次」还是「同类放行」。
const ScopePrefix = "scope:"

// interpreters 是「参数本身就是一段程序」的解释器：`sh -c`、`python -c`
// 换成 prog 级放行等于把整个 shell 交给模型，必须逐次问。
var interpreters = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "fish": true, "dash": true, "ksh": true,
	"cmd": true, "powershell": true, "pwsh": true,
	"python": true, "python3": true, "node": true, "deno": true,
	"perl": true, "ruby": true, "php": true, "osascript": true,
	"env": true, "xargs": true, "eval": true,
}

// subcommandPrograms 是「第一个位置参数就是子命令」的工具链。只对它们做
// 程序+子命令级的放宽：`curl <url>`、`ls <dir>` 这类程序的第一段是数据，
// 拿它当「同类」既没有意义，也容易让人误判覆盖面。
var subcommandPrograms = map[string]bool{
	"go": true, "cargo": true, "dotnet": true,
	"npm": true, "pnpm": true, "yarn": true, "bun": true,
	"mvn": true, "mvnw": true, "gradle": true, "gradlew": true,
	"make": true, "task": true,
}

// runish 是「第二段是任意脚本名」的子命令，需要再带一段才算同类。
var runish = map[string]bool{"run": true, "run-script": true}

type call struct {
	Path  string   `json:"path"`
	Argv  []string `json:"argv"`
	Shell string   `json:"shell"`
}

func decodeArgs(raw []byte) call {
	var c call
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &c)
	}
	return c
}

// splitAlias 把 `lib:notes/a.md` 拆成别名与根内相对路径。
//
// 别名只在第一个冒号前且不含分隔符时成立；`C:\x` 这类盘符不算别名。
func splitAlias(p string) (alias, rel string) {
	i := strings.Index(p, ":")
	if i <= 0 {
		return "", p
	}
	head := p[:i]
	if strings.ContainsAny(head, `/\`) {
		return "", p
	}
	for _, r := range head {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			continue
		}
		return "", p
	}
	return head, p[i+1:]
}

// Scope 返回这次调用的放宽键与给人看的范围说明。
//
// key 为空表示这类调用不参与放宽（只能精确批准），此时 label 也为空。
func Scope(tool string, args []byte) (key, label string) {
	c := decodeArgs(args)
	switch tool {
	case "write_file", "edit_file":
		if c.Path == "" {
			return "", ""
		}
		_, rel := splitAlias(c.Path)
		if safepath.Sensitive(rel) {
			// 敏感路径一次都不能顺带：批一个 `.env` 不该让同目录的
			// `.env.local` 也免问。
			return "", ""
		}
		dir := filepath.Dir(c.Path)
		if dir == "." {
			dir = ""
		}
		return ScopePrefix + "write|dir:" + dir, "目录 " + displayDir(dir)

	case "run_command", "check_command":
		if c.Shell != "" || len(c.Argv) == 0 {
			// shell 原文不可静态拆解；逐条问。
			return "", ""
		}
		prog := filepath.Base(c.Argv[0])
		if interpreters[prog] || !subcommandPrograms[prog] {
			return "", ""
		}
		if len(c.Argv) < 2 || strings.HasPrefix(c.Argv[1], "-") {
			// 没有子命令时只剩程序本身，放行面太大（例如 `find`、`curl`）。
			return "", ""
		}
		if perm.RiskyArgv(c.Argv) {
			// 发布/部署/安装这类底线命令必须每次问；放宽会绕开强制审批。
			return "", ""
		}
		sub := c.Argv[1]
		parts := []string{prog, sub}
		if runish[sub] && len(c.Argv) > 2 && !strings.HasPrefix(c.Argv[2], "-") {
			parts = append(parts, c.Argv[2])
		}
		value := strings.Join(parts, " ")
		return ScopePrefix + "cmd|" + value, "命令 " + value
	}

	if strings.HasPrefix(tool, "mcp__") || strings.HasPrefix(tool, "plugin__") {
		return ScopePrefix + "tool|" + tool, "工具 " + tool
	}
	return "", ""
}

// Describe 是「精确一条」的说明，用在放行列表里。
func Describe(tool string, args []byte) string {
	c := decodeArgs(args)
	switch {
	case c.Path != "":
		return tool + " " + c.Path
	case c.Shell != "":
		return tool + " " + c.Shell
	case len(c.Argv) > 0:
		return tool + " " + strings.Join(c.Argv, " ")
	case len(args) > 0:
		return tool + " " + clip(string(args), 80)
	default:
		return tool
	}
}

func displayDir(dir string) string {
	if dir == "" {
		return "工作区根"
	}
	return dir + "/"
}

func clip(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}
