// Package ticket 实现审批票据：一个只覆盖单条审批、带过期时间的短期凭证。
//
// 为什么不是令牌：访问令牌是身份（能做什么由权限决定），票据是能力——它只
// 描述「可以裁决这一条审批」。票据因此不入库、不参与令牌轮换，签名用的
// secret 与访问令牌也分开。
//
// 形态是 HMAC-SHA256 的无状态签名：
//
//	base64url("v1|approval_id|session_id|exp_unix|nonce") "." base64url(sig)
//
// 任何运行时只要拿到同一份 secret 就能验签，所以多运行时部署不需要额外协调。
package ticket

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// TTL 是票据默认有效期。短到能限制泄漏后果，长到够人从通知里点开并处理。
const TTL = 30 * time.Minute

// ErrInvalid 表示票据格式或签名不对；ErrExpired 表示已过期。
var (
	ErrInvalid = errors.New("ticket: 票据无效")
	ErrExpired = errors.New("ticket: 票据已过期")
)

// Ticket 是一条审批票据的内容。
type Ticket struct {
	ApprovalID string
	SessionID  string
	Expires    time.Time
}

// Issue 签发票据。approvalID 与 sessionID 都会进签名，所以拿到票据的人无法
// 把它改成另一条审批。
func Issue(secret []byte, t Ticket) (string, error) {
	if len(secret) == 0 {
		return "", errors.New("ticket: 缺少签名密钥")
	}
	if t.ApprovalID == "" || t.SessionID == "" {
		return "", errors.New("ticket: approval_id 与 session_id 不能为空")
	}
	if t.Expires.IsZero() {
		return "", errors.New("ticket: 缺少过期时间")
	}
	nonce, err := randomNonce()
	if err != nil {
		return "", err
	}
	payload := fmt.Sprintf("v1|%s|%s|%d|%s",
		t.ApprovalID, t.SessionID, t.Expires.Unix(), nonce)
	sig := sign(secret, payload)
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." +
		base64.RawURLEncoding.EncodeToString(sig), nil
}

// Parse 校验并解出一张票据。now 由调用方传入，便于测试与「服务器时钟为准」。
func Parse(secret []byte, raw string, now time.Time) (Ticket, error) {
	if len(secret) == 0 {
		return Ticket{}, errors.New("ticket: 缺少签名密钥")
	}
	body, sigPart, ok := strings.Cut(strings.TrimSpace(raw), ".")
	if !ok {
		return Ticket{}, ErrInvalid
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return Ticket{}, ErrInvalid
	}
	sig, err := base64.RawURLEncoding.DecodeString(sigPart)
	if err != nil {
		return Ticket{}, ErrInvalid
	}
	payload := string(payloadBytes)
	if !hmac.Equal(sig, sign(secret, payload)) {
		return Ticket{}, ErrInvalid
	}

	parts := strings.Split(payload, "|")
	if len(parts) != 5 || parts[0] != "v1" {
		return Ticket{}, ErrInvalid
	}
	exp, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil {
		return Ticket{}, ErrInvalid
	}
	if parts[1] == "" || parts[2] == "" {
		return Ticket{}, ErrInvalid
	}
	expires := time.Unix(exp, 0)
	if !expires.After(now) {
		return Ticket{ApprovalID: parts[1], SessionID: parts[2], Expires: expires}, ErrExpired
	}
	return Ticket{ApprovalID: parts[1], SessionID: parts[2], Expires: expires}, nil
}

func sign(secret []byte, payload string) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func randomNonce() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf[:]), nil
}
