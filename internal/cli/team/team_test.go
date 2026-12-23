package team_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kennethfan/jiaoag/internal/cli/team"
	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/store"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeCfg(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func runTeam(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = team.Run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestHelpAndUnknownSubcommand(t *testing.T) {
	for _, args := range [][]string{nil, {"-h"}, {"--help"}, {"help"}} {
		code, out, errOut := runTeam(t, args...)
		if code != 0 {
			t.Fatalf("args=%v 退出码 %d（stderr=%s）", args, code, errOut)
		}
		if !strings.Contains(out, "status") || !strings.Contains(out, "users") || !strings.Contains(out, "sessions") {
			t.Fatalf("args=%v 帮助缺少子命令说明：\n%s", args, out)
		}
	}
	for _, args := range [][]string{{"status", "-h"}, {"users", "-h"}, {"sessions", "-h"}} {
		code, out, errOut := runTeam(t, args...)
		if code != 0 {
			t.Fatalf("args=%v 退出码 %d（stderr=%s）", args, code, errOut)
		}
		if !strings.Contains(out, "用法：") {
			t.Fatalf("args=%v 帮助缺少用法：\n%s", args, out)
		}
	}
	code, _, errOut := runTeam(t, "nope")
	if code != 2 || !strings.Contains(errOut, "未知子命令") {
		t.Fatalf("未知子命令应退出 2 并提示，实际 code=%d stderr=%s", code, errOut)
	}
	if code, _, _ := runTeam(t, "status", "-format", "xml"); code != 2 {
		t.Fatalf("非法输出格式应退出 2，实际 %d", code)
	}
	if code, _, _ := runTeam(t, "status", "extra"); code != 2 {
		t.Fatalf("多余参数应退出 2，实际 %d", code)
	}
}

func TestStatusUnconfigured(t *testing.T) {
	cfg := writeCfg(t, `server:
  token: file:/tmp/secret-default
storage:
  db_path: /tmp/does-not-matter.db
  output_dir: /tmp/out
`)
	code, out, errOut := runTeam(t, "status", "-config", cfg)
	if code != 0 {
		t.Fatalf("退出码 %d：%s", code, errOut)
	}
	if !strings.Contains(out, "未配置") || !strings.Contains(out, "default") ||
		!strings.Contains(out, "admin") {
		t.Fatalf("未配置团队的 status 输出不对：\n%s", out)
	}

	code, out, errOut = runTeam(t, "status", "-config", cfg, "-format", "json")
	if code != 0 {
		t.Fatalf("JSON 退出码 %d：%s", code, errOut)
	}
	var view struct {
		TeamDir string `json:"team_dir"`
		Summary string `json:"summary"`
		Prompts int    `json:"prompts"`
		Skills  int    `json:"skills"`
		Memory  bool   `json:"memory"`
		Digest  string `json:"digest"`
		Token   string `json:"token"`
		User    string `json:"user"`
		Role    string `json:"role"`
	}
	if err := json.Unmarshal([]byte(out), &view); err != nil {
		t.Fatalf("JSON 解析失败：%v\n%s", err, out)
	}
	if view.TeamDir != "" || view.Prompts != 0 || view.Skills != 0 || view.Memory || view.Digest != "" {
		t.Fatalf("未配置团队目录的 JSON = %+v", view)
	}
	if view.Token != "default" || view.User != "default" || view.Role != "admin" {
		t.Fatalf("默认令牌身份 = %+v", view)
	}
}

func TestStatusConfiguredTeamDirAndIdentity(t *testing.T) {
	dir := t.TempDir()
	teamDir := filepath.Join(dir, "team-config")
	writeFile(t, filepath.Join(teamDir, "prompts", "10-style.md"), "用中文注释")
	writeFile(t, filepath.Join(teamDir, "skills", "review", "SKILL.md"), "---\nname: review\n---\n正文")
	writeFile(t, filepath.Join(teamDir, "memory.md"), "- 2026-01-01: 先跑 make check")
	cfg := writeCfg(t, `server:
  tokens:
    - name: alice
      value: file:/tmp/secret-alice
      user: alice
      role: member
storage:
  db_path: /tmp/does-not-matter.db
  output_dir: /tmp/out
team:
  dir: `+teamDir+`
`)

	code, out, errOut := runTeam(t, "status", "-config", cfg)
	if code != 0 {
		t.Fatalf("退出码 %d：%s", code, errOut)
	}
	for _, want := range []string{"提示 1 个", "技能 1 个", "记忆 1 份", "alice", "member"} {
		if !strings.Contains(out, want) {
			t.Fatalf("status 输出缺少 %q：\n%s", want, out)
		}
	}
	if strings.Contains(out, "file:") || strings.Contains(out, "secret") {
		t.Fatalf("status 不该泄漏令牌明文：\n%s", out)
	}

	code, out, errOut = runTeam(t, "status", "-config", cfg, "-format", "json")
	if code != 0 {
		t.Fatalf("JSON 退出码 %d：%s", code, errOut)
	}
	var view struct {
		TeamDir string `json:"team_dir"`
		Summary string `json:"summary"`
		Prompts int    `json:"prompts"`
		Skills  int    `json:"skills"`
		Memory  bool   `json:"memory"`
		Digest  string `json:"digest"`
		Token   string `json:"token"`
		User    string `json:"user"`
		Role    string `json:"role"`
	}
	if err := json.Unmarshal([]byte(out), &view); err != nil {
		t.Fatalf("JSON 解析失败：%v\n%s", err, out)
	}
	if view.TeamDir != teamDir || view.Prompts != 1 || view.Skills != 1 || !view.Memory {
		t.Fatalf("团队资产字段不对：%+v", view)
	}
	if len(view.Digest) != 64 {
		t.Fatalf("digest 应为完整 sha256 hex，实际 %q", view.Digest)
	}
	if view.Token != "alice" || view.User != "alice" || view.Role != "member" {
		t.Fatalf("当前令牌身份不对：%+v", view)
	}
}

func TestStatusFallbackProjectMemory(t *testing.T) {
	ws := t.TempDir()
	writeFile(t, filepath.Join(ws, ".jiaoag", "memory", "team.md"), "- 2026-01-01: 项目内兜底记忆")
	cfg := writeCfg(t, `server:
  token: file:/tmp/secret-default
storage:
  db_path: /tmp/does-not-matter.db
  output_dir: /tmp/out
`)
	t.Chdir(ws)

	code, out, errOut := runTeam(t, "status", "-config", cfg, "-format", "json")
	if code != 0 {
		t.Fatalf("退出码 %d：%s", code, errOut)
	}
	var view struct {
		FallbackMemory string `json:"fallback_memory"`
		Memory         bool   `json:"memory"`
		Summary        string `json:"summary"`
	}
	if err := json.Unmarshal([]byte(out), &view); err != nil {
		t.Fatal(err)
	}
	if view.FallbackMemory != ".jiaoag/memory/team.md" || !view.Memory || view.Summary != "记忆 1 份" {
		t.Fatalf("兜底记忆 JSON = %+v", view)
	}
	code, out, errOut = runTeam(t, "status", "-config", cfg)
	if code != 0 || !strings.Contains(out, ".jiaoag/memory/team.md") {
		t.Fatalf("文本输出应显示兜底文件：code=%d out=%s err=%s", code, out, errOut)
	}
}

func cfgWithDB(t *testing.T, dbPath string, serverYAML string) string {
	t.Helper()
	return writeCfg(t, "server:\n"+serverYAML+`storage:
  db_path: `+dbPath+`
  output_dir: `+filepath.Join(filepath.Dir(dbPath), "out")+`
`)
}

func initDB(t *testing.T, dbPath string) {
	t.Helper()
	db, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("打开数据库: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestUsersFallsBackToConfigWhenDBEmpty(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "jiaoag.db")
	initDB(t, dbPath)
	cfg := cfgWithDB(t, dbPath, `  token: file:/tmp/secret-default
  tokens:
    - name: alice
      value: file:/tmp/secret-alice
      user: alice
      role: member
    - name: ci
      value: file:/tmp/secret-ci
      read_only: true
      user: ci
`)

	code, out, errOut := runTeam(t, "users", "-config", cfg)
	if code != 0 {
		t.Fatalf("退出码 %d：%s", code, errOut)
	}
	for _, want := range []string{"default", "alice", "ci", "admin", "member", "viewer", "读写", "只读"} {
		if !strings.Contains(out, want) {
			t.Fatalf("users 输出缺少 %q：\n%s", want, out)
		}
	}
	if strings.Contains(out, "secret") || strings.Contains(out, "file:") {
		t.Fatalf("users 不该输出令牌值：\n%s", out)
	}

	code, out, errOut = runTeam(t, "users", "-config", cfg, "-format", "json")
	if code != 0 {
		t.Fatalf("JSON 退出码 %d：%s", code, errOut)
	}
	var rows []struct {
		Name     string `json:"name"`
		User     string `json:"user"`
		Role     string `json:"role"`
		ReadOnly bool   `json:"read_only"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("JSON 解析失败：%v\n%s", err, out)
	}
	if len(rows) != 3 {
		t.Fatalf("应有 3 个令牌，实际 %+v", rows)
	}
	if rows[0].Name != "alice" || rows[2].Name != "default" || rows[2].Role != "admin" {
		t.Fatalf("应按名字排序且带角色：%+v", rows)
	}
}

func TestUsersUsesDatabaseWhenPopulated(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "jiaoag.db")
	db, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库: %v", err)
	}
	if err := db.CreateServerTokenWithIdentity(ctx, "alice", "hash-alice-secret", false, "alice", "member"); err != nil {
		t.Fatalf("建令牌 alice: %v", err)
	}
	if err := db.CreateServerTokenWithIdentity(ctx, "carol", "hash-carol-secret", true, "carol", ""); err != nil {
		t.Fatalf("建令牌 carol: %v", err)
	}
	if err := db.CreateServerTokenWithIdentity(ctx, "dave", "hash-dave-secret", false, "dave", "member"); err != nil {
		t.Fatalf("建令牌 dave: %v", err)
	}
	if err := db.RevokeServerToken(ctx, "dave"); err != nil {
		t.Fatalf("吊销 dave: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	// 配置里还有别的令牌：库里有行就以库为准，不该出现 onlycfg/dave。
	cfg := cfgWithDB(t, dbPath, `  tokens:
    - name: onlycfg
      value: file:/tmp/secret-onlycfg
      user: onlycfg
      role: admin
`)

	code, out, errOut := runTeam(t, "users", "-config", cfg, "-format", "json")
	if code != 0 {
		t.Fatalf("退出码 %d：%s", code, errOut)
	}
	if strings.Contains(out, "hash-") || strings.Contains(out, "secret") {
		t.Fatalf("JSON 不该包含哈希或明文：\n%s", out)
	}
	var rows []struct {
		Name     string `json:"name"`
		User     string `json:"user"`
		Role     string `json:"role"`
		ReadOnly bool   `json:"read_only"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("JSON 解析失败：%v\n%s", err, out)
	}
	if len(rows) != 2 {
		t.Fatalf("应只剩未吊销的 alice 与 carol：%+v", rows)
	}
	if rows[0].Name != "alice" || rows[0].Role != "member" || rows[0].ReadOnly || rows[0].User != "alice" {
		t.Fatalf("alice 行不对：%+v", rows[0])
	}
	if rows[1].Name != "carol" || rows[1].Role != "viewer" || !rows[1].ReadOnly {
		t.Fatalf("只读令牌应推断为 viewer：%+v", rows[1])
	}
	if strings.Contains(out, "onlycfg") || strings.Contains(out, "dave") {
		t.Fatalf("不该出现配置回退项或已吊销令牌：\n%s", out)
	}
}

func TestUsersMissingDatabaseHint(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "missing.db")
	cfg := cfgWithDB(t, dbPath, `  token: file:/tmp/secret-default
`)
	code, out, errOut := runTeam(t, "users", "-config", cfg)
	if code != 1 {
		t.Fatalf("库不存在应退出 1，实际 %d（out=%s err=%s）", code, out, errOut)
	}
	if !strings.Contains(errOut, "先启动一次 jiaoag") {
		t.Fatalf("应沿用只读 CLI 的提示，实际：%s", errOut)
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("只读命令不该创建数据库：%v", err)
	}
}

func seedSessions(t *testing.T, dbPath string, sessions ...domain.Session) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库: %v", err)
	}
	defer db.Close()
	for _, s := range sessions {
		ev, err := domain.NewEvent(domain.EventSessionCreated, s.ID, "", domain.SessionCreatedPayload{
			Workspace: s.Workspace,
			Title:     s.Title,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.CreateSession(ctx, s, []domain.Event{ev}); err != nil {
			t.Fatalf("建会话 %s: %v", s.ID, err)
		}
	}
}

func seedSharedSessions(t *testing.T, dbPath, wsA, wsB string) {
	t.Helper()
	now := domain.Now()
	seedSessions(t, dbPath,
		domain.Session{ID: "ses_shared_a", Workspace: wsA, Title: "共享 A", Owner: "alice",
			Shared: true, CreatedAt: now.Add(-3 * time.Hour), UpdatedAt: now.Add(-3 * time.Hour)},
		domain.Session{ID: "ses_private_a", Workspace: wsA, Title: "私有 A", Owner: "alice",
			Shared: false, CreatedAt: now.Add(-2 * time.Hour), UpdatedAt: now.Add(-2 * time.Hour)},
		domain.Session{ID: "ses_shared_b", Workspace: wsB, Title: "共享 B", Owner: "bob",
			Shared: true, CreatedAt: now.Add(-1 * time.Hour), UpdatedAt: now.Add(-1 * time.Hour)},
	)
}

func TestSessionsSharedFilteringAndFormats(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "jiaoag.db")
	wsA := filepath.Join(root, "ws-a")
	wsB := filepath.Join(root, "ws-b")
	for _, d := range []string{wsA, wsB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	seedSharedSessions(t, dbPath, wsA, wsB)
	cfg := cfgWithDB(t, dbPath, `  token: file:/tmp/secret-default
`)
	t.Chdir(wsA)

	// 默认当前工作区；--shared 只留共享会话。
	code, out, errOut := runTeam(t, "sessions", "--shared", "-config", cfg, "-format", "json")
	if code != 0 {
		t.Fatalf("退出码 %d：%s", code, errOut)
	}
	var rows []struct {
		ID        string `json:"id"`
		Title     string `json:"title"`
		Owner     string `json:"owner"`
		Workspace string `json:"workspace"`
		Shared    bool   `json:"shared"`
		UpdatedAt int64  `json:"updated_at"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("JSON 解析失败：%v\n%s", err, out)
	}
	if len(rows) != 1 || rows[0].ID != "ses_shared_a" || rows[0].Title != "共享 A" ||
		rows[0].Owner != "alice" || rows[0].Workspace != wsA || !rows[0].Shared || rows[0].UpdatedAt <= 0 {
		t.Fatalf("当前工作区共享会话 = %+v", rows)
	}

	// 文本表格：标题、所有者、共享状态齐全，不混入私有会话。
	code, out, errOut = runTeam(t, "sessions", "--shared", "-config", cfg)
	if code != 0 {
		t.Fatalf("退出码 %d：%s", code, errOut)
	}
	for _, want := range []string{"标题", "所有者", "共享", "最后活动", "共享 A", "alice", "是"} {
		if !strings.Contains(out, want) {
			t.Fatalf("文本输出缺少 %q：\n%s", want, out)
		}
	}
	if strings.Contains(out, "私有 A") || strings.Contains(out, "共享 B") {
		t.Fatalf("默认应只列当前工作区的共享会话：\n%s", out)
	}

	// --shared -all：跨工作区列全部共享会话。
	code, out, errOut = runTeam(t, "sessions", "--shared", "-all", "-config", cfg, "-format", "json")
	if code != 0 {
		t.Fatalf("退出码 %d：%s", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ID != "ses_shared_b" || rows[1].ID != "ses_shared_a" {
		t.Fatalf("-all 共享会话应按最近活动排序：%+v", rows)
	}

	// 指定 -workspace。
	code, out, errOut = runTeam(t, "sessions", "--shared", "-workspace", wsB, "-config", cfg, "-format", "json")
	if code != 0 {
		t.Fatalf("退出码 %d：%s", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != "ses_shared_b" {
		t.Fatalf("-workspace wsB 结果 = %+v", rows)
	}

	// 不加 --shared：列出当前工作区全部会话（含私有）。
	code, out, errOut = runTeam(t, "sessions", "-config", cfg, "-format", "json")
	if code != 0 {
		t.Fatalf("退出码 %d：%s", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("不加 --shared 应列出当前工作区 2 条会话：%+v", rows)
	}
}

func TestSessionsEmptyMessages(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "jiaoag.db")
	wsEmpty := filepath.Join(root, "empty")
	if err := os.MkdirAll(wsEmpty, 0o755); err != nil {
		t.Fatal(err)
	}
	initDB(t, dbPath)
	cfg := cfgWithDB(t, dbPath, `  token: file:/tmp/secret-default
`)
	code, out, errOut := runTeam(t, "sessions", "-config", cfg, "-workspace", wsEmpty)
	if code != 0 || !strings.Contains(out, "没有会话") {
		t.Fatalf("空列表输出不对：code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runTeam(t, "sessions", "--shared", "-config", cfg, "-workspace", wsEmpty)
	if code != 0 || !strings.Contains(out, "没有共享会话") {
		t.Fatalf("空共享列表输出不对：code=%d out=%s err=%s", code, out, errOut)
	}
	// 空 JSON 也应是 [] 而不是 null。
	code, out, errOut = runTeam(t, "sessions", "--shared", "-config", cfg, "-workspace", wsEmpty, "-format", "json")
	if code != 0 || strings.TrimSpace(out) != "[]" {
		t.Fatalf("空 JSON 应为 []：code=%d out=%q err=%s", code, out, errOut)
	}
}

func TestSessionsMissingDatabaseHintAndReadOnly(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "missing.db")
	cfg := cfgWithDB(t, dbPath, `  token: file:/tmp/secret-default
`)
	code, out, errOut := runTeam(t, "sessions", "-config", cfg)
	if code != 1 {
		t.Fatalf("库不存在应退出 1，实际 %d（out=%s err=%s）", code, out, errOut)
	}
	if !strings.Contains(errOut, "先启动一次 jiaoag") {
		t.Fatalf("应沿用只读 CLI 的提示，实际：%s", errOut)
	}

	// 正常库：跑一遍只读命令后库文件字节完全一致。
	root := t.TempDir()
	dbPath = filepath.Join(root, "jiaoag.db")
	ws := filepath.Join(root, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	seedSharedSessions(t, dbPath, ws, ws)
	cfg = cfgWithDB(t, dbPath, `  token: file:/tmp/secret-default
`)
	before, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"status", "-config", cfg},
		{"users", "-config", cfg},
		{"sessions", "--shared", "-all", "-config", cfg},
	} {
		if code, _, errOut := runTeam(t, args...); code != 0 {
			t.Fatalf("args=%v 失败 code=%d err=%s", args, code, errOut)
		}
	}
	after, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("只读命令改动了数据库文件")
	}
}

func TestMissingConfigError(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.yaml")
	code, _, errOut := runTeam(t, "status", "-config", missing)
	if code != 1 || !strings.Contains(errOut, "配置文件不存在") {
		t.Fatalf("配置缺失应退出 1 并提示，实际 code=%d err=%s", code, errOut)
	}
}
