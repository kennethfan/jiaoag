package events

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/store"
)

func TestRunLocalExportsAuditPrincipal(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "jiaoag.db")
	db, err := store.Open(ctx, path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	sess := domain.Session{ID: "ses_p", Workspace: t.TempDir()}
	created, err := domain.NewEvent(domain.EventSessionCreated, sess.ID, "", domain.SessionCreatedPayload{Workspace: sess.Workspace})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateSession(ctx, sess, []domain.Event{created}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	task := domain.Task{ID: "tsk_p", SessionID: sess.ID, Status: domain.TaskQueued, Prompt: "hello"}
	queued, err := domain.NewEvent(domain.EventTaskQueued, sess.ID, task.ID, domain.TaskQueuedPayload{Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateTask(ctx, task, []domain.Event{queued}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	call := domain.ToolCall{ID: "tc_p", TaskID: task.ID, SessionID: sess.ID, Name: "write_file", Status: domain.ToolSucceeded}
	if _, err := db.Apply(ctx, domain.Transition{
		TaskID:   task.ID,
		ToolCall: &call,
		Audit: []domain.AuditRecord{
			{Actor: "user", Principal: "alice", Action: "write.applied", ToolCallID: call.ID, Detail: []byte(`{"path":"a.txt"}`)},
		},
	}); err != nil {
		t.Fatalf("写审计: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	ro, err := store.OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer ro.Close()

	var runErr error
	out := captureStdout(t, func() {
		runErr = runLocal(ctx, ro, path, options{
			sessionID: "ses_p",
			from:      0,
			auditFrom: 0,
			format:    "json",
			untilNow:  true,
		})
	})
	if runErr != nil {
		t.Fatalf("runLocal: %v", runErr)
	}
	if !strings.Contains(out, `"principal":"alice"`) || !strings.Contains(out, `"action":"write.applied"`) {
		t.Fatalf("导出的审计 JSONL 应带 principal：\n%s", out)
	}
}
