package workspace_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/workspace"
)

// mustReal 解析符号链接；macOS 的 /var 是 /private/var 的链接。
func mustReal(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("EvalSymlinks %s: %v", path, err)
	}
	return resolved
}

func TestTempRootsAreRealDirectories(t *testing.T) {
	roots := workspace.TempRoots()
	if len(roots) == 0 {
		t.Fatal("临时目录列表不该为空：写工具靠它接受 /tmp 下的绝对路径")
	}
	seen := map[string]bool{}
	for _, root := range roots {
		if !filepath.IsAbs(root) {
			t.Fatalf("临时根应为绝对路径: %q", root)
		}
		if seen[root] {
			t.Fatalf("临时根重复: %q", root)
		}
		seen[root] = true
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			t.Fatalf("临时根不存在或不是目录: %q %v", root, err)
		}
	}
}

func TestLocateWritableRelativeUsesPrimary(t *testing.T) {
	primary := mustWorkspace(t, t.TempDir())
	target, rel, alias, err := workspace.LocateWritable(primary, nil, "notes/a.md")
	if err != nil {
		t.Fatalf("相对路径应直接可用: %v", err)
	}
	if rel != "notes/a.md" || alias != "" || target.Root() != primary.Root() {
		t.Fatalf("解析结果不对: rel=%q alias=%q target=%q", rel, alias, target.Root())
	}
}

func TestLocateWritableAbsoluteInsidePrimary(t *testing.T) {
	root := t.TempDir()
	primary := mustWorkspace(t, root)
	abs := filepath.Join(root, "sub", "a.txt")

	target, rel, alias, err := workspace.LocateWritable(primary, nil, abs)
	if err != nil {
		t.Fatalf("主根内的绝对路径应被接受: %v", err)
	}
	if alias != "" || rel != filepath.Join("sub", "a.txt") || target.Root() != primary.Root() {
		t.Fatalf("解析结果不对: rel=%q alias=%q target=%q", rel, alias, target.Root())
	}
}

func TestLocateWritableAbsoluteInsideAdditionalRoot(t *testing.T) {
	primary := mustWorkspace(t, t.TempDir())
	libRoot := t.TempDir()
	roots, err := workspace.NewRoots(primary, []workspace.NamedRoot{{Alias: "lib", Path: libRoot}})
	if err != nil {
		t.Fatalf("建附加根: %v", err)
	}

	target, rel, alias, err := workspace.LocateWritable(primary, roots, filepath.Join(libRoot, "x.go"))
	if err != nil {
		t.Fatalf("附加根内的绝对路径应被接受: %v", err)
	}
	if alias != "lib" || rel != "x.go" || target.Root() != mustReal(t, libRoot) {
		t.Fatalf("解析结果不对: rel=%q alias=%q target=%q", rel, alias, target.Root())
	}
}

func TestLocateWritableAbsoluteInsideTemp(t *testing.T) {
	primary := mustWorkspace(t, t.TempDir())
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "nested"), 0o750); err != nil {
		t.Fatalf("建目录: %v", err)
	}
	abs := filepath.Join(dir, "nested", "main.go")

	target, rel, alias, err := workspace.LocateWritable(primary, nil, abs)
	if err != nil {
		t.Fatalf("临时目录内的绝对路径应被接受（工具层不该比审批层更严）: %v", err)
	}
	if alias != "" {
		t.Fatalf("临时目录没有别名: %q", alias)
	}
	if want := filepath.Join(filepath.Base(filepath.Dir(abs)), "main.go"); !strings.HasSuffix(rel, want) {
		t.Fatalf("rel 应相对临时根: %q", rel)
	}
	if !strings.HasPrefix(filepath.Join(mustReal(t, filepath.Dir(abs)), "main.go"), target.Root()+string(filepath.Separator)) {
		t.Fatalf("target 应包含目标: target=%q abs=%q", target.Root(), abs)
	}
}

func TestLocateWritableRejectsOutside(t *testing.T) {
	primary := mustWorkspace(t, t.TempDir())
	// 根外的绝对路径：既不在会话根，也不在临时目录。
	outside := filepath.Join(os.TempDir(), "..", "jiaoag-outside-check", "a.txt")
	if _, _, _, err := workspace.LocateWritable(primary, nil, outside); !errors.Is(err, workspace.ErrOutsideWritable) {
		t.Fatalf("根外绝对路径应被拒，实际 %v", err)
	}
	if _, _, _, err := workspace.LocateWritable(primary, nil, ""); !errors.Is(err, workspace.ErrOutsideWritable) {
		t.Fatalf("空路径应被拒，实际 %v", err)
	}
}

func TestLocateWritableRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	primary := mustWorkspace(t, root)
	outside := t.TempDir()

	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("建符号链接失败（可能不支持）: %v", err)
	}
	// 链接本身在主根里，但指向根外：必须按真实路径定位，不能被当成主根内。
	target, _, _, err := workspace.LocateWritable(primary, nil, filepath.Join(link, "a.txt"))
	if err != nil {
		t.Fatalf("真实路径落在临时目录，应按临时根接受: %v", err)
	}
	if target.Root() == primary.Root() {
		t.Fatalf("不能把符号链接逃逸当成主根内: %q", target.Root())
	}
	if target.Root() != mustReal(t, outside) && !strings.HasPrefix(mustReal(t, outside), target.Root()) {
		t.Fatalf("target 应是链接目标所在的根: target=%q outside=%q", target.Root(), outside)
	}
}

func TestWriteCreatesMissingParentDirectories(t *testing.T) {
	root := t.TempDir()
	ws := mustWorkspace(t, root)
	if err := ws.Write(filepath.Join("a", "b", "c.txt"), []byte("hi")); err != nil {
		t.Fatalf("写文件应自动建父目录: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "a", "b", "c.txt"))
	if err != nil || string(data) != "hi" {
		t.Fatalf("内容不对: %q %v", data, err)
	}
}
