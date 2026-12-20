package store_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/store"
)

func TestSessionOwnerAndShareRoundTrip(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "jiaoag.db"))
	if err != nil {
		t.Fatalf("打开数据库: %v", err)
	}
	defer db.Close()

	if _, err := db.CreateSession(ctx, domain.Session{
		ID: "ses_share", Workspace: t.TempDir(), Owner: "alice",
	}, nil); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	got, err := db.GetSession(ctx, "ses_share")
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if got.Owner != "alice" || got.Shared {
		t.Fatalf("新会话 owner/shared = %q/%v，应为 alice/false", got.Owner, got.Shared)
	}

	got.Shared = true
	if _, err := db.SetSessionShared(ctx, got, nil); err != nil {
		t.Fatalf("SetSessionShared: %v", err)
	}
	reloaded, err := db.GetSession(ctx, "ses_share")
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if !reloaded.Shared || reloaded.Owner != "alice" {
		t.Fatalf("共享后应保留 owner 并置 shared，实际 owner=%q shared=%v", reloaded.Owner, reloaded.Shared)
	}
}
