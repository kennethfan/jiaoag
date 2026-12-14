package store_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/store"
)

func TestSessionModeRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "jiaoag.db"))
	if err != nil {
		t.Fatalf("打开数据库: %v", err)
	}
	defer s.Close()

	if _, err := s.CreateSession(ctx, domain.Session{
		ID:        "ses_1",
		Workspace: t.TempDir(),
	}, nil); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	// 新会话落在 work：读回来是零值或显式 work，两者界面都按 work 处理。
	got, err := s.GetSession(ctx, "ses_1")
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if got.Mode != "" && got.Mode != domain.ModeWork {
		t.Fatalf("默认模式 = %q，应为 work", got.Mode)
	}

	got.Mode = domain.ModePlan
	if _, err := s.SetSessionMode(ctx, got, nil); err != nil {
		t.Fatalf("SetSessionMode: %v", err)
	}
	reloaded, err := s.GetSession(ctx, "ses_1")
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if reloaded.Mode != domain.ModePlan {
		t.Fatalf("读回模式 = %q，应为 plan", reloaded.Mode)
	}
}
