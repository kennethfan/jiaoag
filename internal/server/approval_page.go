package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/protocol"
	ticketpkg "github.com/kennethfan/jiaoag/internal/ticket"
)

// approvalState 是手机页面轮询的响应：待审批的原始载荷 + 当前裁决状态。
type approvalState struct {
	Status     string          `json:"status"` // pending | resolved | expired
	Decision   string          `json:"decision,omitempty"`
	Note       string          `json:"note,omitempty"`
	ResolvedAt int64           `json:"resolved_at,omitempty"`
	ExpiresAt  int64           `json:"expires_at"`
	SessionID  string          `json:"session_id"`
	ApprovalID string          `json:"approval_id"`
	Payload    json.RawMessage `json:"payload,omitempty"`
}

// handleApprovalState 是 GET /m/a/{ticket}/state：票据即身份。
//
// 三种失败（没带票据、签名不对、查不到）统一 404，不区分原因：票据本身
// 携带 approval id，区分错误会把「这个 id 存在过」变成可探测信息。
//
// 过期票据仍返回最后一次已知状态（页面据此显示「已过期，去桌面端处理」），
// 但裁决走 WS，由票据验签直接拒绝过期票据。
func (s *Server) handleApprovalState(w http.ResponseWriter, r *http.Request) {
	t, err := s.ticketFromRaw(r.PathValue("ticket"))
	if err != nil {
		s.writeApprovalProblem(w, http.StatusNotFound)
		return
	}
	if s.app == nil {
		s.writeApprovalProblem(w, http.StatusServiceUnavailable)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	state := approvalState{
		Status:     "pending",
		ExpiresAt:  t.Expires.UnixMilli(),
		SessionID:  t.SessionID,
		ApprovalID: t.ApprovalID,
	}
	approval, err := s.app.GetApproval(ctx, domain.ApprovalID(t.ApprovalID))
	switch {
	case err == nil:
		if approval.Decision != "" {
			state.Status = "resolved"
			state.Decision = string(approval.Decision)
			state.Note = approval.Note
			if !approval.ResolvedAt.IsZero() {
				state.ResolvedAt = approval.ResolvedAt.UnixMilli()
			}
		}
	case errors.Is(err, domain.ErrNotFound):
		s.writeApprovalProblem(w, http.StatusNotFound)
		return
	default:
		s.writeApprovalProblem(w, http.StatusInternalServerError)
		return
	}

	if state.Status == "pending" {
		if time.Now().After(t.Expires) {
			state.Status = "expired"
		}
		raws, err := s.app.PendingApprovalPayloads(ctx, domain.SessionID(t.SessionID))
		if err == nil {
			for _, raw := range raws {
				var p domain.ApprovalRequestedPayload
				if json.Unmarshal(raw, &p) != nil {
					continue
				}
				if string(p.ApprovalID) == t.ApprovalID {
					state.Payload = raw
					break
				}
			}
		}
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) writeApprovalProblem(w http.ResponseWriter, status int) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, map[string]string{
		"error":   protocol.CodeForbidden,
		"message": "审批链接无效或已过期",
	})
}

// ticketFromRaw 解析一张票据（页面与状态接口共用；不区分失败原因）。
func (s *Server) ticketFromRaw(raw string) (ticketpkg.Ticket, error) {
	t, err := ticketpkg.Parse(s.ticketSecret, raw, time.Now())
	if err != nil && errors.Is(err, ticketpkg.ErrExpired) {
		// 过期票据仍允许读状态，只是不能再裁决。
		return t, nil
	}
	return t, err
}
