package rpc_test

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

func sharedStack(t *testing.T) (*boot.Stack, rpc.Service) {
	t.Helper()
	dir := t.TempDir()
	body := strings.NewReplacer(
		"%DB%", filepath.Join(dir, "data", "jiaoag.db"),
		"%OUT%", filepath.Join(dir, "out"),
		"%POLICY%", filepath.Join(dir, "policy.d"),
	).Replace(procsConfig)
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatalf("写入配置: %v", err)
	}
	stack, err := boot.Open(context.Background(), boot.Options{
		CfgPath: cfgPath,
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("boot.Open: %v", err)
	}
	t.Cleanup(stack.Close)
	return stack, stack.Core
}

func codeOf(err error) string {
	if err == nil {
		return ""
	}
	return rpc.CodeOf(err)
}

func TestPrivateSessionHiddenFromOtherUsers(t *testing.T) {
	ctx := context.Background()
	st, svc := sharedStack(t)
	alice := rpc.Principal{TokenName: "alice", User: "alice", Role: "member"}
	bob := rpc.Principal{TokenName: "bob", User: "bob", Role: "member"}
	dir := t.TempDir()

	sess, err := svc.SessionCreate(ctx, alice, protocol.SessionCreatePayload{Workspace: dir, Title: "alice 的会话"})
	if err != nil {
		t.Fatalf("SessionCreate: %v", err)
	}
	if sess.Owner != "alice" || sess.Shared {
		t.Fatalf("新会话的 owner/shared = %q/%v，应为 alice/false", sess.Owner, sess.Shared)
	}

	// 默认私有：同工作区的其他人既看不到列表也看不到会话。
	bobList, err := svc.SessionManage(ctx, bob, protocol.SessionManagePayload{Workspace: dir})
	if err != nil {
		t.Fatalf("bob SessionManage: %v", err)
	}
	if len(bobList.Sessions) != 0 {
		t.Fatalf("私有会话不该出现在别人的列表里：%+v", bobList.Sessions)
	}
	all, err := svc.SessionList(ctx, bob)
	if err != nil {
		t.Fatalf("bob SessionList: %v", err)
	}
	if len(all.Sessions) != 0 {
		t.Fatalf("私有会话不该出现在别人的 session.list 里：%+v", all.Sessions)
	}
	aliceList, err := svc.SessionManage(ctx, alice, protocol.SessionManagePayload{Workspace: dir})
	if err != nil || len(aliceList.Sessions) != 1 {
		t.Fatalf("所有者应能看到自己的会话：%v %+v", err, aliceList.Sessions)
	}

	// 订阅私有会话被拒；所有者的写操作照常。
	if _, _, err := st.Streams.Subscribe(ctx, bob, protocol.EventSubscribePayload{SessionID: sess.ID}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("别人订阅私有会话应 forbidden，实际 %v", err)
	}
	if _, err := svc.SessionRename(ctx, bob, protocol.SessionRenamePayload{SessionID: sess.ID, Title: "x"}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("别人改私有会话应 forbidden，实际 %v", err)
	}
	if _, err := svc.SessionRename(ctx, alice, protocol.SessionRenamePayload{SessionID: sess.ID, Title: "alice 改的"}); err != nil {
		t.Fatalf("所有者改名应成功：%v", err)
	}
}

func TestSharedSessionIsReadOnlyForSameWorkspace(t *testing.T) {
	ctx := context.Background()
	st, svc := sharedStack(t)
	alice := rpc.Principal{TokenName: "alice", User: "alice", Role: "member"}
	bob := rpc.Principal{TokenName: "bob", User: "bob", Role: "member"}
	viewer := rpc.Principal{TokenName: "ci", User: "ci", Role: "viewer", ReadOnly: true}
	dir := t.TempDir()

	sess, err := svc.SessionCreate(ctx, alice, protocol.SessionCreatePayload{Workspace: dir, Title: "共享给我的"})
	if err != nil {
		t.Fatalf("SessionCreate: %v", err)
	}
	shared, err := svc.SessionShare(ctx, alice, protocol.SessionSharePayload{SessionID: sess.ID, Shared: true})
	if err != nil {
		t.Fatalf("SessionShare: %v", err)
	}
	if !shared.Shared || shared.Owner != "alice" {
		t.Fatalf("共享后的负载 = %+v", shared)
	}

	// 同工作区的其他成员能在列表里看到（带 shared/owner）。
	bobList, err := svc.SessionManage(ctx, bob, protocol.SessionManagePayload{Workspace: dir})
	if err != nil || len(bobList.Sessions) != 1 {
		t.Fatalf("共享后 bob 应看到 1 条：%v %+v", err, bobList.Sessions)
	}
	got := bobList.Sessions[0]
	if !got.Shared || got.Owner != "alice" {
		t.Fatalf("列表项应带 shared/owner：%+v", got)
	}
	// 非所有者可以订阅（含 viewer 只读令牌）。
	if _, cancel, err := st.Streams.Subscribe(ctx, bob, protocol.EventSubscribePayload{SessionID: sess.ID}); err != nil {
		t.Fatalf("bob 订阅共享会话失败：%v", err)
	} else {
		cancel()
	}
	if _, cancel, err := st.Streams.Subscribe(ctx, viewer, protocol.EventSubscribePayload{SessionID: sess.ID}); err != nil {
		t.Fatalf("viewer 订阅共享会话失败：%v", err)
	} else {
		cancel()
	}

	// 非所有者的写命令一律 forbidden：共享只读，不共享控制权。
	if _, err := svc.TaskSubmit(ctx, bob, protocol.TaskSubmitPayload{SessionID: sess.ID, Text: "hi"}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("共享会话提交任务应 forbidden，实际 %v", err)
	}
	if err := svc.ApprovalResolve(ctx, bob, protocol.ApprovalResolvePayload{SessionID: sess.ID, ApprovalID: "apr_x", Decision: "allow_once"}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("共享会话裁决审批应 forbidden，实际 %v", err)
	}
	if _, err := svc.SessionRename(ctx, bob, protocol.SessionRenamePayload{SessionID: sess.ID, Title: "x"}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("共享会话改名应 forbidden，实际 %v", err)
	}
	if _, err := svc.SessionMode(ctx, bob, protocol.SessionModePayload{SessionID: sess.ID, Mode: "plan"}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("共享会话改模式应 forbidden，实际 %v", err)
	}
	if _, err := svc.SessionShare(ctx, bob, protocol.SessionSharePayload{SessionID: sess.ID, Shared: false}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("非所有者不能撤回共享，实际 %v", err)
	}
	if err := svc.SessionDelete(ctx, bob, protocol.SessionDeletePayload{SessionID: sess.ID}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("共享会话删除应 forbidden，实际 %v", err)
	}
	// viewer 令牌仍然被只读校验拦住（即使会话共享）。
	if _, err := svc.TaskSubmit(ctx, viewer, protocol.TaskSubmitPayload{SessionID: sess.ID, Text: "hi"}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("viewer 写操作应 forbidden，实际 %v", err)
	}

	// 所有者本人对共享会话照常可写。
	if _, err := svc.SessionRename(ctx, alice, protocol.SessionRenamePayload{SessionID: sess.ID, Title: "alice 改名"}); err != nil {
		t.Fatalf("所有者改名应成功：%v", err)
	}
}

func TestUnshareEndsObserverSubscription(t *testing.T) {
	ctx := context.Background()
	st, svc := sharedStack(t)
	alice := rpc.Principal{TokenName: "alice", User: "alice", Role: "member"}
	bob := rpc.Principal{TokenName: "bob", User: "bob", Role: "member"}
	dir := t.TempDir()

	sess, err := svc.SessionCreate(ctx, alice, protocol.SessionCreatePayload{Workspace: dir, Title: "临时共享"})
	if err != nil {
		t.Fatalf("SessionCreate: %v", err)
	}
	if _, err := svc.SessionShare(ctx, alice, protocol.SessionSharePayload{SessionID: sess.ID, Shared: true}); err != nil {
		t.Fatalf("SessionShare: %v", err)
	}
	frames, cancel, err := st.Streams.Subscribe(ctx, bob, protocol.EventSubscribePayload{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("bob 订阅共享会话失败：%v", err)
	}
	defer cancel()

	// 等回放结束（拿到首帧即可，随后取消共享事件经本地 hub 到达）。
	select {
	case <-frames:
	case <-time.After(3 * time.Second):
		t.Fatal("订阅没有收到回放帧")
	}

	if _, err := svc.SessionShare(ctx, alice, protocol.SessionSharePayload{SessionID: sess.ID, Shared: false}); err != nil {
		t.Fatalf("撤回共享: %v", err)
	}

	// 旁观者的订阅应以 forbidden 错误帧结束（「会话已取消共享」）。
	deadline := time.After(3 * time.Second)
	for {
		select {
		case env, ok := <-frames:
			if !ok {
				t.Fatal("订阅关闭前应收到一条「会话已取消共享」错误帧")
			}
			if env.Type != protocol.TypeError {
				continue
			}
			var p protocol.ErrorPayload
			if err := env.Decode(&p); err != nil {
				t.Fatalf("解码错误帧: %v", err)
			}
			if p.Code != protocol.CodeForbidden || !strings.Contains(p.Message, "取消共享") {
				t.Fatalf("错误帧不对：%+v", p)
			}
			goto closed
		case <-deadline:
			t.Fatal("撤回共享后订阅没有结束")
		}
	}

closed:
	// 之后的新订阅被拒，列表里也不再出现。
	if _, _, err := st.Streams.Subscribe(ctx, bob, protocol.EventSubscribePayload{SessionID: sess.ID}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("撤回后 bob 订阅应 forbidden，实际 %v", err)
	}
	list, err := svc.SessionManage(ctx, bob, protocol.SessionManagePayload{Workspace: dir})
	if err != nil {
		t.Fatalf("SessionManage: %v", err)
	}
	if len(list.Sessions) != 0 {
		t.Fatalf("撤回后 bob 不该再看到会话：%+v", list.Sessions)
	}
}

func TestUnownedLegacySessionStaysWritable(t *testing.T) {
	ctx := context.Background()
	_, svc := sharedStack(t)
	// 未绑定用户的旧会话（owner 为空）：按旧行为任何可写调用者都能操作。
	legacy := rpc.Principal{TokenName: "local"}
	alice := rpc.Principal{TokenName: "alice", User: "alice", Role: "member"}
	sess, err := svc.SessionCreate(ctx, legacy, protocol.SessionCreatePayload{Workspace: t.TempDir(), Title: "旧会话"})
	if err != nil {
		t.Fatalf("SessionCreate: %v", err)
	}
	if sess.Owner != "" {
		t.Fatalf("未绑定用户的调用者建的会话 owner 应为空，实际 %q", sess.Owner)
	}
	if _, err := svc.SessionRename(ctx, alice, protocol.SessionRenamePayload{SessionID: sess.ID, Title: "仍可改"}); err != nil {
		t.Fatalf("无主旧会话应保持可写：%v", err)
	}
}
