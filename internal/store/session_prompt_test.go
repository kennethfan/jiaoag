package store_test

import (
	"context"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/store"
)

// 附加提示要能往返，并同时落一条 session.prompted：回放靠事件，不靠会话行。
func TestSetSessionPromptRoundTrip(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, t.TempDir()+"/jiaoag.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	created, err := domain.NewEvent(domain.EventSessionCreated, "ses_prompt", "",
		domain.SessionCreatedPayload{Workspace: "/tmp/ws"})
	if err != nil {
		t.Fatal(err)
	}
	sess := domain.Session{ID: "ses_prompt", Workspace: "/tmp/ws", Provider: "p", Model: "m", Title: "t"}
	if _, err := db.CreateSession(ctx, sess, []domain.Event{created}); err != nil {
		t.Fatal(err)
	}

	ev, err := domain.NewEvent(domain.EventSessionPrompted, sess.ID, "",
		domain.SessionPromptedPayload{Text: "只改 docs/"})
	if err != nil {
		t.Fatal(err)
	}
	sess.PromptAppend = "只改 docs/"
	if _, err := db.SetSessionPrompt(ctx, sess, []domain.Event{ev}); err != nil {
		t.Fatal(err)
	}

	got, err := db.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PromptAppend != "只改 docs/" {
		t.Fatalf("附加提示没有落库: %q", got.PromptAppend)
	}

	events, err := db.Replay(ctx, sess.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	last := events[len(events)-1]
	if last.Type != domain.EventSessionPrompted {
		t.Fatalf("最后一条事件应为 session.prompted，实际 %s", last.Type)
	}

	// 空串表示清掉。
	sess.PromptAppend = ""
	if _, err := db.SetSessionPrompt(ctx, sess, nil); err != nil {
		t.Fatal(err)
	}
	got, err = db.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PromptAppend != "" {
		t.Fatalf("清空后仍读到 %q", got.PromptAppend)
	}

	// 不存在的会话要报 ErrNotFound，不能静默成功。
	missing := domain.Session{ID: "ses_nope"}
	if _, err := db.SetSessionPrompt(ctx, missing, nil); err == nil {
		t.Fatal("不存在的会话应当报错")
	}
}
