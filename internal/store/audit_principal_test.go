package store_test

import (
	"context"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
)

func TestAuditPrincipalReadsBack(t *testing.T) {
	ctx := context.Background()
	s, _ := openStore(t)
	sess := seedSession(t, s)
	task := seedTask(t, s, sess)
	call := domain.ToolCall{ID: "tc_p", TaskID: task.ID, SessionID: sess.ID, Name: "write_file", Status: domain.ToolSucceeded}
	if _, err := s.Apply(ctx, domain.Transition{
		TaskID:   task.ID,
		ToolCall: &call,
		Audit: []domain.AuditRecord{
			{Actor: "user", Principal: "alice", Action: "write.applied", ToolCallID: call.ID},
			{Actor: "policy", Action: "write.auto", ToolCallID: call.ID},
		},
	}); err != nil {
		t.Fatalf("写审计: %v", err)
	}

	records, err := s.ListAudit(ctx, 0, 10)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("审计条数 = %d", len(records))
	}
	if records[0].Principal != "alice" || records[0].Actor != "user" {
		t.Fatalf("人工审计 principal/actor = %q/%q", records[0].Principal, records[0].Actor)
	}
	if records[1].Principal != "" || records[1].Actor != "policy" {
		t.Fatalf("策略审计不该有 principal：%+v", records[1])
	}

	recent, err := s.RecentAudit(ctx, task.ID, 10)
	if err != nil {
		t.Fatalf("RecentAudit: %v", err)
	}
	found := false
	for _, r := range recent {
		if r.Action == "write.applied" {
			found = true
			if r.Principal != "alice" {
				t.Fatalf("RecentAudit 的 principal = %q，期望 alice", r.Principal)
			}
		}
	}
	if !found {
		t.Fatalf("RecentAudit 缺少 write.applied：%+v", recent)
	}
}
