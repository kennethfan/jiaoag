// Package safepath 判断仓库内相对路径是否属于「改坏了会静默出事」的那一类。
//
// 这里只做纯字符串判定：调用方负责先确认路径确实在根内。抽成独立包是因为
// 两个地方都要用——写入免审（agent）与会话级放行的放宽（app）——两处各写一份
// 迟早会漂移，而漂移的方向往往是「某处漏了 .env」。
package safepath

import "strings"

// Sensitive 报告相对路径是否属于敏感路径。
//
// 只看路径形态，不看文件内容。规则刻意保守：多问一次审批的代价远小于
// 让一次「同类放行」顺带覆盖了密钥文件。
func Sensitive(rel string) bool {
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		switch part {
		case ".git", ".jiaoag", ".agents":
			return true
		case ".github":
			// 任意层级的 .github/workflows 都是 CI 定义：改它等于改「下次
			// push 会执行什么」，不该被目录级放行顺带覆盖。
			if i+1 < len(parts) && parts[i+1] == "workflows" {
				return true
			}
		}
	}
	base := parts[len(parts)-1]
	switch base {
	case "AGENTS.md", "MEMORY.md", ".npmrc", ".netrc", ".git-credentials", ".pgpass":
		return true
	}
	// 构建入口：make 已在命令白名单里免审，如果 Makefile 也能静默改写，
	// 就等于「改脚本 → 自动执行」的免审链路。改它必须让人看 diff。
	if base == "Makefile" || base == "makefile" || base == "GNUmakefile" ||
		strings.HasSuffix(strings.ToLower(base), ".mk") {
		return true
	}
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return true
	}
	for _, prefix := range []string{"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519"} {
		if strings.HasPrefix(base, prefix) {
			return true
		}
	}
	for _, suffix := range []string{".pem", ".p12", ".pfx", ".keystore", ".jks", ".kdbx", ".ppk"} {
		if strings.HasSuffix(strings.ToLower(base), suffix) {
			return true
		}
	}
	return false
}
