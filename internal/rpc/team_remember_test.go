package rpc_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/protocol"
	"github.com/kennethfan/jiaoag/internal/rpc"
	"github.com/kennethfan/jiaoag/internal/team"
)

// /team-remember 走独立 RPC：只有会话所有者且可写的令牌能调用，共享只读仍拒绝。
func TestTeamRememberOnlyOwnerCanCall(t *testing.T) {
	ctx := context.Background()
	_, svc := sharedStack(t)
	alice := rpc.Principal{TokenName: "alice", User: "alice", Role: "member"}
	bob := rpc.Principal{TokenName: "bob", User: "bob", Role: "member"}
	viewer := rpc.Principal{TokenName: "ci", User: "ci", Role: "viewer", ReadOnly: true}
	dir := t.TempDir()

	sess, err := svc.SessionCreate(ctx, alice, protocol.SessionCreatePayload{Workspace: dir, Title: "团队记忆"})
	if err != nil {
		t.Fatalf("SessionCreate: %v", err)
	}

	out, err := svc.TeamRemember(ctx, alice, protocol.TeamRememberPayload{SessionID: sess.ID, Text: "先跑 make check"})
	if err != nil {
		t.Fatalf("所有者追加团队记忆失败：%v", err)
	}
	if out.Path != team.ProjectMemoryRel {
		t.Fatalf("回执落点 = %q，期望 %q", out.Path, team.ProjectMemoryRel)
	}
	if !strings.Contains(out.Entry, "先跑 make check") {
		t.Fatalf("回执条目 = %q", out.Entry)
	}
	got, err := os.ReadFile(filepath.Join(dir, team.ProjectMemoryRel))
	if err != nil {
		t.Fatalf("读取兜底文件: %v", err)
	}
	if !strings.Contains(string(got), "先跑 make check") {
		t.Fatalf("文件内容 = %q", got)
	}

	// 非所有者被拒绝，共享后仍然只读。
	if _, err := svc.TeamRemember(ctx, bob, protocol.TeamRememberPayload{SessionID: sess.ID, Text: "bob 的条目"}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("非所有者应 forbidden，实际 %v", err)
	}
	if _, err := svc.SessionShare(ctx, alice, protocol.SessionSharePayload{SessionID: sess.ID, Shared: true}); err != nil {
		t.Fatalf("SessionShare: %v", err)
	}
	if _, err := svc.TeamRemember(ctx, bob, protocol.TeamRememberPayload{SessionID: sess.ID, Text: "bob 的条目"}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("共享会话非所有者应 forbidden，实际 %v", err)
	}
	if _, err := svc.TeamRemember(ctx, viewer, protocol.TeamRememberPayload{SessionID: sess.ID, Text: "ci 的条目"}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("viewer 应 forbidden，实际 %v", err)
	}

	// 空内容由 app 校验，返回 bad_request。
	if _, err := svc.TeamRemember(ctx, alice, protocol.TeamRememberPayload{SessionID: sess.ID, Text: "  "}); codeOf(err) != protocol.CodeBadRequest {
		t.Fatalf("空内容应 bad_request，实际 %v", err)
	}
}
