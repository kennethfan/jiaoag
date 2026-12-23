package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kennethfan/jiaoag/internal/protocol"
	"github.com/kennethfan/jiaoag/internal/team"
)

// /team-remember 经 WebSocket 发 team.remember，回 team.remembered，并把条目落到兜底文件。
func TestTeamRememberOverWS(t *testing.T) {
	ts, _ := newLedgerServer(t)
	conn := helloConn(t, ts)
	dir := t.TempDir()
	sessionID := createSessionIn(t, conn, dir, "团队记忆")

	env, err := protocol.New(protocol.TypeTeamRemember, protocol.TeamRememberPayload{
		SessionID: sessionID,
		Text:      "先跑 make check",
	})
	if err != nil {
		t.Fatal(err)
	}
	write(t, conn, env)

	reply := readEnvelope(t, conn)
	if reply.Type != protocol.TypeTeamRemembered {
		t.Fatalf("回帧 = %s：%s", reply.Type, reply.Payload)
	}
	var p protocol.TeamRememberedPayload
	if err := reply.Decode(&p); err != nil {
		t.Fatal(err)
	}
	if p.Path != team.ProjectMemoryRel || !strings.Contains(p.Entry, "先跑 make check") {
		t.Fatalf("回帧载荷 = %+v", p)
	}
	got, err := os.ReadFile(filepath.Join(dir, team.ProjectMemoryRel))
	if err != nil {
		t.Fatalf("读取落盘文件: %v", err)
	}
	if !strings.Contains(string(got), "先跑 make check") {
		t.Fatalf("文件内容 = %q", got)
	}
}
