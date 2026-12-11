package events

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/store"
)

func TestResolveSessionPrefix(t *testing.T) {
	ids := []string{"ses_aaa111", "ses_aab222", "ses_bbb333"}

	if got, err := resolveSessionPrefix(ids, "ses_aaa111"); err != nil || got != "ses_aaa111" {
		t.Fatalf("完整 id 应直接命中，得到 %q / %v", got, err)
	}
	if got, err := resolveSessionPrefix(ids, "ses_bbb"); err != nil || got != "ses_bbb333" {
		t.Fatalf("唯一前缀应补全，得到 %q / %v", got, err)
	}
	if _, err := resolveSessionPrefix(ids, "ses_aa"); err == nil || !strings.Contains(err.Error(), "请多给几位") {
		t.Fatalf("歧义前缀应报错并列候选，得到 %v", err)
	}
	if _, err := resolveSessionPrefix(ids, "ses_zzz"); err == nil || !strings.Contains(err.Error(), "没有匹配") {
		t.Fatalf("未知前缀应报没匹配，得到 %v", err)
	}
	if _, err := resolveSessionPrefix(ids, "  "); err == nil {
		t.Fatal("空 id 应报错")
	}
}

// 直连模式同样接受前缀：列表里显示的是短 id，手抄完整 id 没有意义。
func TestRunLocalResolvesSessionPrefix(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "jiaoag.db")
	db, err := store.Open(ctx, path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for _, id := range []string{"ses_prefix_1", "ses_other_2"} {
		ev, err := domain.NewEvent(domain.EventSessionCreated, domain.SessionID(id), "", domain.SessionCreatedPayload{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.CreateSession(ctx, domain.Session{ID: domain.SessionID(id), Workspace: t.TempDir()}, []domain.Event{ev}); err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	ro, err := store.OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer ro.Close()

	var runErr error
	out := captureStdout(t, func() {
		runErr = runLocal(ctx, ro, path, options{
			sessionID: "ses_prefix",
			from:      0,
			auditFrom: 0,
			format:    "json",
			untilNow:  true,
		})
	})
	if runErr != nil {
		t.Fatalf("runLocal: %v", runErr)
	}
	if !strings.Contains(out, `"session_id":"ses_prefix_1"`) {
		t.Fatalf("应导出补全后的会话，实际:\n%s", out)
	}
	if strings.Contains(out, "ses_other_2") {
		t.Fatalf("不该导出别的会话:\n%s", out)
	}

	// 歧义前缀要明确报错，而不是静默挑一条。
	ro2, err := store.OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro2.Close()
	err = runLocal(ctx, ro2, path, options{sessionID: "ses_", from: 0, auditFrom: 0, format: "json", untilNow: true})
	if err == nil || !strings.Contains(err.Error(), "请多给几位") {
		t.Fatalf("歧义前缀应报错，得到 %v", err)
	}
}
