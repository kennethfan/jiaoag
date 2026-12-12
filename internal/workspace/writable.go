package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrOutsideWritable 表示路径既不在工作区/附加根，也不在临时目录里。
var ErrOutsideWritable = errors.New("workspace: 路径不在可写范围内")

// TempRoots 返回允许写入的临时目录（已解析符号链接、去重、只留存在的）。
//
// 与审批层「工作区与临时目录内的写入免审」用的是同一组根：工具层如果比审批层
// 更严，用户会看到「明明说了免审却写不进去」，模型只能退回 shell。两处必须一致。
func TempRoots() []string {
	candidates := []string{os.TempDir(), "/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp"}
	seen := make(map[string]bool, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, p := range candidates {
		if p == "" {
			continue
		}
		resolved, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		resolved = filepath.Clean(resolved)
		if seen[resolved] {
			continue
		}
		if info, err := os.Stat(resolved); err != nil || !info.IsDir() {
			continue
		}
		seen[resolved] = true
		out = append(out, resolved)
	}
	return out
}

// LocateWritable 把用户给的写入路径解析成「根 + 根内相对路径」。
//
// 相对路径仍按会话根/附加根解析（与读取一致）；绝对路径额外允许落在临时目录
// 里——那是「写个临时脚本/临时项目」的自然写法，也是免审范围的一部分。
// 返回的 alias 为空表示不是附加根（主根或临时目录），展示路径由调用方决定。
func LocateWritable(primary *Workspace, r *Roots, path string) (target *Workspace, rel, alias string, err error) {
	spec := strings.TrimSpace(path)
	if spec == "" {
		return nil, "", "", fmt.Errorf("%w: 路径为空", ErrOutsideWritable)
	}
	if !filepath.IsAbs(spec) {
		if r != nil {
			return r.Resolve(spec)
		}
		if primary == nil {
			return nil, "", "", fmt.Errorf("%w: 路径为空", ErrOutsideWritable)
		}
		return primary, spec, "", nil
	}

	resolved, ok := resolveExisting(spec)
	if !ok {
		return nil, "", "", fmt.Errorf("%w: %s", ErrOutsideWritable, spec)
	}

	type candidate struct {
		path  string
		alias string
	}
	var roots []candidate
	if primary != nil {
		roots = append(roots, candidate{path: primary.Root()})
	}
	if r != nil {
		for _, extra := range r.Extra() {
			roots = append(roots, candidate{path: extra.Path, alias: extra.Alias})
		}
	}
	for _, dir := range TempRoots() {
		roots = append(roots, candidate{path: dir})
	}

	best := -1
	for i := range roots {
		if !within(roots[i].path, resolved) {
			continue
		}
		if best < 0 || len(roots[i].path) > len(roots[best].path) {
			best = i
		}
	}
	if best < 0 {
		return nil, "", "", fmt.Errorf("%w: %s", ErrOutsideWritable, spec)
	}

	rootPath := roots[best].path
	rel, err = filepath.Rel(rootPath, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, "", "", fmt.Errorf("%w: %s", ErrOutsideWritable, spec)
	}
	ws, err := New(rootPath)
	if err != nil {
		return nil, "", "", err
	}
	return ws, rel, roots[best].alias, nil
}

// resolveExisting 解析路径的真实位置，路径（或其父目录）还不存在也能处理。
//
// 新建文件是最常见的写入：目标不存在时不能直接失败，而要一路向上找到最近的
// 已存在目录、解析它的符号链接，再把剩下的段拼回去。不这样做，macOS 的
// /var → /private/var 会让「临时目录里的绝对路径」永远匹配不上。
func resolveExisting(spec string) (string, bool) {
	clean := filepath.Clean(spec)
	rest := ""
	for {
		if resolved, err := filepath.EvalSymlinks(clean); err == nil {
			return filepath.Clean(filepath.Join(resolved, rest)), true
		}
		parent := filepath.Dir(clean)
		if parent == clean {
			return "", false
		}
		rest = filepath.Join(filepath.Base(clean), rest)
		clean = parent
	}
}

// within 报告 path 是否等于 root 或位于其下（两侧都应是已解析的绝对路径）。
func within(root, path string) bool {
	if root == "" {
		return false
	}
	if path == root {
		return true
	}
	return strings.HasPrefix(path, root+string(filepath.Separator))
}
