package tui

import (
	"os"
	"path/filepath"
	"strings"
)

// gitBranch 不启动子进程，直接读 .git/HEAD。
//
// 为了状态行里一个分支名去 fork 一个 git，代价与风险都不值：HEAD 的文件格式
// 是稳定的（`ref: refs/heads/main` 或裸 commit）。worktree 里 .git 是文件，
// 内容形如 `gitdir: /path/to/wt`，再读那里的 HEAD。
func gitBranch(root string) string {
	if root == "" {
		return ""
	}
	dir := filepath.Join(root, ".git")
	if fi, err := os.Stat(dir); err == nil && !fi.IsDir() {
		data, err := os.ReadFile(dir)
		if err != nil {
			return ""
		}
		line := strings.TrimSpace(string(data))
		if !strings.HasPrefix(line, "gitdir:") {
			return ""
		}
		dir = strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(root, dir)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, "HEAD"))
	if err != nil {
		return ""
	}
	head := strings.TrimSpace(string(data))
	if ref, ok := strings.CutPrefix(head, "ref: refs/heads/"); ok {
		return ref
	}
	if len(head) >= 8 {
		// 分离头指针：给短 id，够定位就行。
		return head[:8]
	}
	return ""
}
