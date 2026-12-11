package ticket

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

var secret = []byte("0123456789abcdef0123456789abcdef")

func TestIssueAndParseRoundTrip(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	raw, err := Issue(secret, Ticket{
		ApprovalID: "apr_1", SessionID: "ses_1", Expires: now.Add(TTL),
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse(secret, raw, now)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if got.ApprovalID != "apr_1" || got.SessionID != "ses_1" {
		t.Fatalf("解出的内容不对: %+v", got)
	}
	if !got.Expires.Equal(now.Add(TTL).Truncate(time.Second)) {
		t.Errorf("过期时间不对: %v", got.Expires)
	}
}

func TestParseRejectsExpired(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	raw, err := Issue(secret, Ticket{ApprovalID: "apr_1", SessionID: "ses_1", Expires: now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(secret, raw, now); !errors.Is(err, ErrExpired) {
		t.Fatalf("期望 ErrExpired，得到 %v", err)
	}
}

func TestParseRejectsTampering(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	raw, err := Issue(secret, Ticket{
		ApprovalID: "apr_1", SessionID: "ses_1", Expires: now.Add(TTL),
	})
	if err != nil {
		t.Fatal(err)
	}
	// payload 是 base64 的，所以要先解出来改内容再拼回去，签名必须对不上。
	body, sigPart, _ := strings.Cut(raw, ".")
	payload, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		t.Fatal(err)
	}
	forgedPayload := strings.Replace(string(payload), "apr_1", "apr_2", 1)
	if forgedPayload == string(payload) {
		t.Fatal("测试本身没有改到 payload")
	}
	forged := base64.RawURLEncoding.EncodeToString([]byte(forgedPayload)) + "." + sigPart
	if _, err := Parse(secret, forged, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("篡改后应判无效，得到 %v", err)
	}
}

func TestParseRejectsWrongSecret(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	raw, err := Issue(secret, Ticket{
		ApprovalID: "apr_1", SessionID: "ses_1", Expires: now.Add(TTL),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse([]byte("another-secret"), raw, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("换 secret 后应判无效，得到 %v", err)
	}
}

func TestIssueRejectsMissingFields(t *testing.T) {
	exp := time.Now().Add(TTL)
	cases := map[string]Ticket{
		"缺 approval": {SessionID: "ses_1", Expires: exp},
		"缺 session":  {ApprovalID: "apr_1", Expires: exp},
		"缺过期":        {ApprovalID: "apr_1", SessionID: "ses_1"},
	}
	for name, tk := range cases {
		if _, err := Issue(secret, tk); err == nil {
			t.Errorf("%s 应报错", name)
		}
	}
	if _, err := Issue(nil, Ticket{ApprovalID: "a", SessionID: "s", Expires: exp}); err == nil {
		t.Error("缺 secret 应报错")
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	now := time.Now()
	for _, raw := range []string{"", "no-dot", "a.b", "...."} {
		if _, err := Parse(secret, raw, now); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q 应判无效，得到 %v", raw, err)
		}
	}
}
