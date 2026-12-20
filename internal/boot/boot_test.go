package boot_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kennethfan/jiaoag/internal/boot"
	"github.com/kennethfan/jiaoag/internal/protocol"
	"github.com/kennethfan/jiaoag/internal/rpc"
)

const testConfig = `server:
  listen: 127.0.0.1:0
  token: test-token
storage:
  db_path: %DB%
  output_dir: %OUT%
policy:
  dir: %POLICY%
providers:
  - name: p
    type: openai
    base_url: http://127.0.0.1:1/v1
    model: m
    api_key: k
`

func writeConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	body := strings.NewReplacer(
		"%DB%", filepath.Join(dir, "data", "jiaoag.db"),
		"%OUT%", filepath.Join(dir, "out"),
		"%POLICY%", filepath.Join(dir, "policy.d"),
	).Replace(testConfig)
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("写入配置: %v", err)
	}
	return path
}

func open(t *testing.T, cfgPath string) *boot.Stack {
	t.Helper()
	stack, err := boot.Open(context.Background(), boot.Options{
		CfgPath: cfgPath,
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("boot.Open: %v", err)
	}
	return stack
}

// 同一数据目录允许多个运行时：调度靠任务占位与租约，不靠文件锁。
func TestOpenAllowsMultipleRuntimes(t *testing.T) {
	cfgPath := writeConfig(t)
	first := open(t, cfgPath)
	second := open(t, cfgPath)

	if first.RuntimeID() == second.RuntimeID() {
		t.Fatalf("两个运行时应当有不同的 id：%q", first.RuntimeID())
	}
	live, err := first.DB().LiveRuntimes(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("LiveRuntimes: %v", err)
	}
	if len(live) != 2 {
		t.Fatalf("应当看到 2 个存活运行时，实际 %d", len(live))
	}

	second.Close()
	live, err = first.DB().LiveRuntimes(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("LiveRuntimes: %v", err)
	}
	if len(live) != 1 || live[0].ID != first.RuntimeID() {
		t.Fatalf("关掉一个后应当只剩第一个，实际 %+v", live)
	}
	first.Close()
}

// 内嵌模式下 TUI 真的能拿到契约与事件流，不依赖端口。
func TestOpenServesSessionsWithoutNetwork(t *testing.T) {
	stack := open(t, writeConfig(t))
	defer stack.Close()

	ctx := context.Background()
	sess, err := stack.Core.SessionCreate(ctx, rpc.Owner(), protocol.SessionCreatePayload{
		Workspace: t.TempDir(),
		Title:     "内嵌",
	})
	if err != nil {
		t.Fatalf("SessionCreate: %v", err)
	}
	list, err := stack.Core.SessionManage(ctx, rpc.Owner(), protocol.SessionManagePayload{All: true})
	if err != nil {
		t.Fatalf("SessionManage: %v", err)
	}
	if len(list.Sessions) != 1 || list.Sessions[0].ID != sess.ID {
		t.Fatalf("会话清单不对: %+v", list.Sessions)
	}

	frames, cancel, err := stack.Streams.Subscribe(ctx, rpc.Owner(), protocol.EventSubscribePayload{SessionID: sess.ID, FromSeq: 0})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer cancel()
	env, ok := <-frames
	if !ok {
		t.Fatal("事件流提前关闭")
	}
	if env.Type != protocol.TypeEvent {
		t.Fatalf("首帧类型 %s", env.Type)
	}
	if env.SessionID != sess.ID {
		t.Fatalf("事件帧缺少会话号: %+v", env)
	}
}

// /status 的数据来自装配时的自述：策略与后端必须是真的，工具数不能为零。
func TestOpenDescribesRuntime(t *testing.T) {
	stack := open(t, writeConfig(t))
	defer stack.Close()

	info, err := stack.Core.RuntimeInfo(context.Background(), rpc.Owner())
	if err != nil {
		t.Fatalf("RuntimeInfo: %v", err)
	}
	if info.PolicyVersion == "" || info.PolicyHash == "" || info.PolicyRules == 0 {
		t.Fatalf("策略信息不完整: %+v", info)
	}
	if info.Backend == "" {
		t.Fatalf("缺少执行后端: %+v", info)
	}
	if info.BuiltinTools < 10 {
		t.Fatalf("内置工具数不对: %d", info.BuiltinTools)
	}
	if info.MaxRounds == 0 {
		t.Fatalf("轮次上限应回落到默认值: %+v", info)
	}
	if info.RuntimeID == "" || info.Kind == "" {
		t.Fatalf("缺少运行时标识: %+v", info)
	}
}
