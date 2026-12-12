package boot

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/kennethfan/jiaoag/internal/domain"
	impkg "github.com/kennethfan/jiaoag/internal/im"
)

// fakeSender 记录推过来的卡片，供断言。
type fakeSender struct {
	cards chan impkg.Card
	err   error
}

func (f *fakeSender) Name() string { return "fake" }

func (f *fakeSender) Start(context.Context, impkg.Handler) {}

func (f *fakeSender) SendApproval(_ context.Context, c impkg.Card) error {
	f.cards <- c
	return f.err
}

func (f *fakeSender) Close() {}

func approvalEvent(t *testing.T, p domain.ApprovalRequestedPayload) domain.Event {
	t.Helper()
	ev, err := domain.NewEvent(domain.EventApprovalRequested, "ses_1", "tsk_1", p)
	if err != nil {
		t.Fatalf("构造事件: %v", err)
	}
	return ev
}

func TestObserveIMPushesApprovalCard(t *testing.T) {
	sender := &fakeSender{cards: make(chan impkg.Card, 1)}
	s := &Stack{im: []impkg.Channel{sender}, log: slog.Default()}
	ev := approvalEvent(t, domain.ApprovalRequestedPayload{
		ApprovalID: "apr_1", Kind: domain.ApprovalDiff, Path: "notes/a.md",
		Reason: "工作区外写入需要确认",
	})
	link := func(approvalID, sessionID string) (string, string) {
		if approvalID != "apr_1" || sessionID != "ses_1" {
			t.Errorf("链接生成器收到 %s/%s", approvalID, sessionID)
		}
		return "https://example.com/m/a/t", "/m/a/t"
	}

	s.observeIM(ev, link)

	select {
	case card := <-sender.cards:
		if card.ApprovalID != "apr_1" || card.SessionID != "ses_1" || card.TaskID != "tsk_1" {
			t.Fatalf("卡片标识不对: %+v", card)
		}
		if card.Summary != "notes/a.md" || card.Kind != domain.ApprovalDiff {
			t.Fatalf("卡片内容不对: %+v", card)
		}
		if card.DetailURL != "https://example.com/m/a/t" {
			t.Fatalf("详情链接未透传: %+v", card)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("2 秒内没收到卡片")
	}
}

func TestObserveIMIgnoresOtherEvents(t *testing.T) {
	sender := &fakeSender{cards: make(chan impkg.Card, 1)}
	s := &Stack{im: []impkg.Channel{sender}, log: slog.Default()}
	ev, err := domain.NewEvent(domain.EventTaskStatus, "ses_1", "tsk_1", domain.TaskStatusPayload{
		From: domain.TaskRunning, To: domain.TaskCompleted,
	})
	if err != nil {
		t.Fatalf("构造事件: %v", err)
	}
	s.observeIM(ev, nil)
	select {
	case c := <-sender.cards:
		t.Fatalf("非审批事件不该推卡片: %+v", c)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestObserveIMWithoutBotIsNoop(t *testing.T) {
	s := &Stack{log: slog.Default()}
	s.observeIM(approvalEvent(t, domain.ApprovalRequestedPayload{ApprovalID: "apr_1"}), nil)
	// 没有机器人时只要求不 panic。
}

func TestObserveIMKeepsRelativePathWhenNoPublicURL(t *testing.T) {
	sender := &fakeSender{cards: make(chan impkg.Card, 1)}
	s := &Stack{im: []impkg.Channel{sender}, log: slog.Default()}
	ev := approvalEvent(t, domain.ApprovalRequestedPayload{
		ApprovalID: "apr_1", Kind: domain.ApprovalCommand, Command: []string{"rm", "-rf", "build"},
	})
	s.observeIM(ev, func(string, string) (string, string) { return "", "/m/a/t" })

	select {
	case card := <-sender.cards:
		if card.DetailURL != "" || card.DetailPath != "/m/a/t" {
			t.Fatalf("无 public_url 时应只给相对路径: %+v", card)
		}
		if card.Summary != "rm -rf build" {
			t.Fatalf("命令摘要不对: %q", card.Summary)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("2 秒内没收到卡片")
	}
}

// 保证 payload 解析走的是真实的 ApprovalRequestedPayload 形状。
func TestObserveIMDecodesPayload(t *testing.T) {
	raw := `{"approval_id":"apr_9","kind":"external","tool":"mcp__fs__write","args":"{\"path\":\"a\"}"}`
	var p domain.ApprovalRequestedPayload
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatalf("payload 结构变了: %v", err)
	}
	if p.ApprovalID != "apr_9" || p.Tool != "mcp__fs__write" {
		t.Fatalf("解析结果不对: %+v", p)
	}
}
