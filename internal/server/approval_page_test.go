package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kennethfan/jiaoag/internal/config"
	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/store"
	ticketpkg "github.com/kennethfan/jiaoag/internal/ticket"
)

// ticketServer 起一个带票据密钥的测试服务端，并种下一条待审批。
func ticketServer(t *testing.T) (*httptest.Server, *store.Store, []byte, domain.SessionID, domain.ApprovalID) {
	t.Helper()
	ctx := context.Background()
	cfg := tokenConfig(t, config.ServerToken{Name: "seed", Value: "seed-token"})
	ts, srv, db := newDBTokenServer(t, cfg)

	secret := []byte("test-approval-secret")
	srv.SetApprovalSecret(secret)

	sid := domain.SessionID("ses_ticket")
	ev, err := domain.NewEvent(domain.EventSessionCreated, sid, "", domain.SessionCreatedPayload{
		Workspace: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateSession(ctx, domain.Session{
		ID: sid, Workspace: t.TempDir(), CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}, []domain.Event{ev}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	taskID := domain.TaskID("tsk_ticket")
	if _, err := db.CreateTask(ctx, domain.Task{
		ID: taskID, SessionID: sid, Status: domain.TaskRunning,
		Prompt: "改一下配置", CreatedAt: time.Now(),
	}, nil); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	approvalID := domain.ApprovalID("apr_ticket")
	requested, err := domain.NewEvent(domain.EventApprovalRequested, sid, taskID, domain.ApprovalRequestedPayload{
		ApprovalID: approvalID, Kind: domain.ApprovalDiff, Risk: domain.RiskMedium,
		Path: ".env", Diff: "--- a/.env\n+++ b/.env\n@@ -1 +1 @@\n-a\n+b\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Apply(ctx, domain.Transition{
		TaskID: taskID,
		To:     domain.TaskWaitingApproval,
		Approval: &domain.Approval{
			ID: approvalID, TaskID: taskID, Kind: domain.ApprovalDiff,
			Risk: domain.RiskMedium, RequestedAt: time.Now(),
		},
		Events: []domain.Event{requested},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	return ts, db, secret, sid, approvalID
}

func issueTicket(t *testing.T, secret []byte, approvalID domain.ApprovalID, sessionID domain.SessionID, ttl time.Duration) string {
	t.Helper()
	raw, err := ticketpkg.Issue(secret, ticketpkg.Ticket{
		ApprovalID: string(approvalID),
		SessionID:  string(sessionID),
		Expires:    time.Now().Add(ttl),
	})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	return raw
}

func getState(t *testing.T, base, ticket string) (int, approvalState) {
	t.Helper()
	res, err := http.Get(base + "/m/a/" + ticket + "/state")
	if err != nil {
		t.Fatalf("GET state: %v", err)
	}
	defer res.Body.Close()
	var out approvalState
	if res.StatusCode == http.StatusOK {
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatalf("decode: %v", err)
		}
	} else {
		_, _ = io.Copy(io.Discard, res.Body)
	}
	return res.StatusCode, out
}

func TestApprovalStateReportsPendingWithPayload(t *testing.T) {
	env, _, secret, sid, aid := ticketServer(t)
	ticket := issueTicket(t, secret, aid, sid, 10*time.Minute)

	code, st := getState(t, env.URL, ticket)
	if code != http.StatusOK {
		t.Fatalf("pending 状态期望 200，得到 %d", code)
	}
	if st.Status != "pending" {
		t.Fatalf("期望 pending，得到 %q", st.Status)
	}
	if st.ApprovalID != string(aid) || st.SessionID != string(sid) {
		t.Errorf("票据标识透传错误: %+v", st)
	}
	if len(st.Payload) == 0 {
		t.Fatal("pending 时应带上 approval.requested 载荷")
	}
	var payload domain.ApprovalRequestedPayload
	if err := json.Unmarshal(st.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Path != ".env" || payload.Diff == "" {
		t.Errorf("载荷内容不对: %+v", payload)
	}
}

func TestApprovalStateRejectsBadTicket(t *testing.T) {
	env, _, secret, sid, aid := ticketServer(t)
	good := issueTicket(t, secret, aid, sid, 10*time.Minute)

	cases := []string{
		"garbage",
		good + "x",
		issueTicket(t, []byte("other-secret"), aid, sid, time.Minute),
	}
	for _, raw := range cases {
		if code, _ := getState(t, env.URL, raw); code != http.StatusNotFound {
			t.Errorf("坏票据 %q 期望 404，得到 %d", raw, code)
		}
	}
}

func TestApprovalStateShowsExpired(t *testing.T) {
	env, _, secret, sid, aid := ticketServer(t)
	ticket := issueTicket(t, secret, aid, sid, -time.Minute)

	code, st := getState(t, env.URL, ticket)
	if code != http.StatusOK {
		t.Fatalf("过期票据读状态应仍为 200，得到 %d", code)
	}
	if st.Status != "expired" {
		t.Fatalf("期望 expired，得到 %q", st.Status)
	}
}

func TestApprovalStateAfterResolve(t *testing.T) {
	env, db, secret, sid, aid := ticketServer(t)
	ticket := issueTicket(t, secret, aid, sid, 10*time.Minute)

	ctx := context.Background()
	if _, err := db.ResolveApprovalDecision(ctx, aid, domain.DecisionDeny, domain.SourceUser, "手机上拒绝的", "", time.Now(), nil); err != nil {
		t.Fatalf("ResolveApprovalDecision: %v", err)
	}

	code, st := getState(t, env.URL, ticket)
	if code != http.StatusOK {
		t.Fatalf("已裁决期望 200，得到 %d", code)
	}
	if st.Status != "resolved" || st.Decision != string(domain.DecisionDeny) {
		t.Fatalf("期望 resolved/deny，得到 %+v", st)
	}
	if st.Note != "手机上拒绝的" {
		t.Errorf("期望回显备注，得到 %q", st.Note)
	}
}

func TestMobilePageIsServedForAnyPathUnderM(t *testing.T) {
	env, _, secret, sid, aid := ticketServer(t)
	ticket := issueTicket(t, secret, aid, sid, time.Minute)

	for _, path := range []string{"/m/a/" + ticket, "/m/"} {
		res, err := http.Get(env.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s 期望 200，得到 %d", path, res.StatusCode)
		}
		if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("%s Content-Type 期望 text/html，得到 %q", path, ct)
		}
		if !strings.Contains(string(body), `id="allow"`) || !strings.Contains(string(body), "/m.js") {
			t.Errorf("%s 返回的不是审批页", path)
		}
	}
}
