package app_test

import (
	"context"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
)

func TestSetSessionModeRecordsEvent(t *testing.T) {
	a := newApp(t)
	ctx := context.Background()

	sess, err := a.CreateSession(ctx, t.TempDir(), "openai", "gpt-x", "模式")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	// 新建会话默认是 work：库里不写 'work' 也只是零值，界面按 work 处理。
	if sess.Mode != "" && sess.Mode != domain.ModeWork {
		t.Fatalf("新会话模式 = %q，应为空或 work", sess.Mode)
	}

	got, err := a.SetSessionMode(ctx, sess.ID, "plan")
	if err != nil {
		t.Fatalf("SetSessionMode: %v", err)
	}
	if got.Mode != domain.ModePlan {
		t.Fatalf("模式 = %q，应为 plan", got.Mode)
	}
	if !got.UpdatedAt.After(sess.UpdatedAt) {
		t.Fatalf("updated_at 未推进：%v <= %v", got.UpdatedAt, sess.UpdatedAt)
	}

	events, err := a.Replay(ctx, sess.ID, 0, 0)
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	last := events[len(events)-1]
	if last.Type != domain.EventSessionUpdated {
		t.Fatalf("最后一条事件 = %s，期望 %s", last.Type, domain.EventSessionUpdated)
	}
	var payload domain.SessionUpdatedPayload
	if err := last.Decode(&payload); err != nil {
		t.Fatalf("解码 session.updated: %v", err)
	}
	if payload.Mode != string(domain.ModePlan) {
		t.Fatalf("事件里的模式 = %q，应为 plan", payload.Mode)
	}

	// 同一模式重复设置是幂等的：shift+tab 会一路按过去，不该每次都写事件。
	before := len(events)
	if _, err := a.SetSessionMode(ctx, sess.ID, "plan"); err != nil {
		t.Fatalf("重复设置: %v", err)
	}
	after, err := a.Replay(ctx, sess.ID, 0, 0)
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if len(after) != before {
		t.Fatalf("重复设置同一模式不该写事件：%d → %d", before, len(after))
	}

	// 非法档位必须在应用层就拒掉，别等到任务构造时才发现。
	if _, err := a.SetSessionMode(ctx, sess.ID, "auto"); err == nil {
		t.Fatal("非法模式应报错")
	}
}
