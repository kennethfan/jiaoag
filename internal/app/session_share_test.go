package app_test

import (
	"context"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
)

func TestSetSessionSharedRecordsEvent(t *testing.T) {
	a := newApp(t)
	ctx := context.Background()

	sess, err := a.CreateSessionOwned(ctx, "alice", t.TempDir(), "openai", "gpt-x", "共享")
	if err != nil {
		t.Fatalf("CreateSessionOwned: %v", err)
	}
	if sess.Owner != "alice" || sess.Shared {
		t.Fatalf("新会话 owner/shared = %q/%v", sess.Owner, sess.Shared)
	}

	shared, err := a.SetSessionShared(ctx, sess.ID, true)
	if err != nil {
		t.Fatalf("SetSessionShared: %v", err)
	}
	if !shared.Shared {
		t.Fatal("共享开关未置真")
	}
	events, err := a.Replay(ctx, sess.ID, 0, 0)
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	last := events[len(events)-1]
	if last.Type != domain.EventSessionUpdated {
		t.Fatalf("最后一条事件 = %s，期望 session.updated", last.Type)
	}
	var payload domain.SessionUpdatedPayload
	if err := last.Decode(&payload); err != nil {
		t.Fatalf("解码 session.updated: %v", err)
	}
	if payload.Shared == nil || !*payload.Shared {
		t.Fatalf("事件应带 shared=true，实际 %+v", payload)
	}

	// 同一值重复设置是幂等的：不写事件。
	before := len(events)
	if _, err := a.SetSessionShared(ctx, sess.ID, true); err != nil {
		t.Fatalf("重复设置: %v", err)
	}
	after, err := a.Replay(ctx, sess.ID, 0, 0)
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if len(after) != before {
		t.Fatalf("重复设置同一值不该写事件：%d → %d", before, len(after))
	}

	// 撤回共享：事件里 shared=false（指针非 nil）。
	if _, err := a.SetSessionShared(ctx, sess.ID, false); err != nil {
		t.Fatalf("撤回共享: %v", err)
	}
	events, err = a.Replay(ctx, sess.ID, 0, 0)
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	last = events[len(events)-1]
	var off domain.SessionUpdatedPayload
	if err := last.Decode(&off); err != nil {
		t.Fatalf("解码 session.updated: %v", err)
	}
	if off.Shared == nil || *off.Shared {
		t.Fatalf("撤回时事件应带 shared=false 指针，实际 %+v", off)
	}
}
