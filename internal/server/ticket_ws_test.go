package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/protocol"
)

func dialTicket(t *testing.T, base, ticket string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.Dial(context.Background(), base+"?ticket="+ticket, nil)
	if err != nil {
		t.Fatalf("带票据握手失败: %v", err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func ticketHello(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	env, err := protocol.New(protocol.TypeClientHello, protocol.ClientHelloPayload{
		ClientVersion: "test", ProtocolVersion: protocol.Version,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Write(context.Background(), conn, env); err != nil {
		t.Fatalf("写 client.hello: %v", err)
	}
}

func sendTicketFrame(t *testing.T, conn *websocket.Conn, typ string, payload any) {
	t.Helper()
	env, err := protocol.New(typ, payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Write(context.Background(), conn, env); err != nil {
		t.Fatalf("写 %s: %v", typ, err)
	}
}

// expectError 读到一条错误帧并返回 code/message；超时则失败。
func expectError(t *testing.T, conn *websocket.Conn) protocol.ErrorPayload {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		var env protocol.Envelope
		if err := wsjson.Read(ctx, conn, &env); err != nil {
			t.Fatalf("等待错误帧: %v", err)
		}
		if env.Type != protocol.TypeError {
			continue
		}
		var p protocol.ErrorPayload
		if err := env.Decode(&p); err != nil {
			t.Fatal(err)
		}
		return p
	}
}

func TestTicketCanResolveItsOwnApproval(t *testing.T) {
	ts, db, secret, sid, aid := ticketServer(t)
	ticket := issueTicket(t, secret, aid, sid, 10*time.Minute)

	conn := dialTicket(t, wsURL(ts), ticket)
	ticketHello(t, conn)
	sendTicketFrame(t, conn, protocol.TypeApprovalResolve, protocol.ApprovalResolvePayload{
		SessionID: string(sid), ApprovalID: string(aid), Decision: string(domain.DecisionAllowOnce),
	})

	deadline := time.Now().Add(3 * time.Second)
	for {
		ap, err := db.GetApproval(context.Background(), aid)
		if err == nil && ap.Decision == domain.DecisionAllowOnce {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("票据没有把审批落定: %+v err=%v", ap, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestTicketCannotIssueOtherCommands(t *testing.T) {
	ts, _, secret, sid, aid := ticketServer(t)
	ticket := issueTicket(t, secret, aid, sid, 10*time.Minute)

	conn := dialTicket(t, wsURL(ts), ticket)
	ticketHello(t, conn)
	sendTicketFrame(t, conn, protocol.TypeTaskSubmit, protocol.TaskSubmitPayload{Text: "跑个命令"})
	if p := expectError(t, conn); p.Code != protocol.CodeForbidden {
		t.Fatalf("期望 forbidden，得到 %s: %s", p.Code, p.Message)
	}
}

func TestTicketCannotResolveAnotherApproval(t *testing.T) {
	ts, _, secret, sid, aid := ticketServer(t)
	ticket := issueTicket(t, secret, aid, sid, 10*time.Minute)

	conn := dialTicket(t, wsURL(ts), ticket)
	ticketHello(t, conn)
	sendTicketFrame(t, conn, protocol.TypeApprovalResolve, protocol.ApprovalResolvePayload{
		SessionID: string(sid), ApprovalID: "apr_someone_else", Decision: string(domain.DecisionAllowOnce),
	})
	if p := expectError(t, conn); p.Code != protocol.CodeForbidden {
		t.Fatalf("越权裁决期望 forbidden，得到 %s: %s", p.Code, p.Message)
	}
}

func TestTicketCannotAllowSession(t *testing.T) {
	ts, _, secret, sid, aid := ticketServer(t)
	ticket := issueTicket(t, secret, aid, sid, 10*time.Minute)

	conn := dialTicket(t, wsURL(ts), ticket)
	ticketHello(t, conn)
	sendTicketFrame(t, conn, protocol.TypeApprovalResolve, protocol.ApprovalResolvePayload{
		SessionID: string(sid), ApprovalID: string(aid), Decision: string(domain.DecisionAllowSession),
	})
	if p := expectError(t, conn); p.Code != protocol.CodeForbidden {
		t.Fatalf("allow_session 期望 forbidden，得到 %s: %s", p.Code, p.Message)
	}
}

func TestExpiredTicketIsRejectedOnHandshake(t *testing.T) {
	ts, _, secret, sid, aid := ticketServer(t)
	ticket := issueTicket(t, secret, aid, sid, -time.Minute)

	_, res, err := websocket.Dial(context.Background(), wsURL(ts)+"?ticket="+ticket, nil)
	if err == nil {
		t.Fatal("过期票据不应完成握手")
	}
	if res == nil || res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("期望 401，得到 %+v", res)
	}
}
