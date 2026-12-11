package server

import (
	"context"
	"testing"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/protocol"
)

// session.prompt 走的是写命令：普通令牌能改，回帧带 prompt_append，库里也落事件。
func TestSessionPromptOverWS(t *testing.T) {
	ts, application := newLedgerServer(t)
	conn := helloConn(t, ts)
	sessionID := createSessionIn(t, conn, t.TempDir(), "提示")

	env, err := protocol.New(protocol.TypeSessionPrompt, protocol.SessionPromptPayload{
		SessionID: sessionID,
		Text:      "只改 docs/，不要碰代码",
	})
	if err != nil {
		t.Fatal(err)
	}
	write(t, conn, env)

	reply := readEnvelope(t, conn)
	if reply.Type != protocol.TypeSessionPrompted {
		t.Fatalf("回帧 = %s：%s", reply.Type, reply.Payload)
	}
	var sess protocol.SessionPayload
	if err := reply.Decode(&sess); err != nil {
		t.Fatal(err)
	}
	if sess.PromptAppend != "只改 docs/，不要碰代码" {
		t.Fatalf("回帧里的附加提示 = %q", sess.PromptAppend)
	}

	// 落库 + 事件：另一个客户端重放时要能拿回来。
	stored, err := application.GetSession(context.Background(), domain.SessionID(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	if stored.PromptAppend != "只改 docs/，不要碰代码" {
		t.Fatalf("库里的附加提示 = %q", stored.PromptAppend)
	}

	// 空串清空。
	env, err = protocol.New(protocol.TypeSessionPrompt, protocol.SessionPromptPayload{SessionID: sessionID})
	if err != nil {
		t.Fatal(err)
	}
	write(t, conn, env)
	reply = readEnvelope(t, conn)
	if reply.Type != protocol.TypeSessionPrompted {
		t.Fatalf("清空回帧 = %s：%s", reply.Type, reply.Payload)
	}
	var cleared protocol.SessionPayload
	if err := reply.Decode(&cleared); err != nil {
		t.Fatal(err)
	}
	if cleared.PromptAppend != "" {
		t.Fatalf("清空后仍带 %q", cleared.PromptAppend)
	}
}
