package rpc

import (
	"context"
	"strings"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/protocol"
)

// AllowanceList 列出会话内仍然生效的放行。
//
// 读操作不拦只读令牌：知道「哪些操作被放行了」本身就是观测信息，
// 真正的风险在撤销。
func (c *Core) AllowanceList(ctx context.Context, _ Principal, in protocol.AllowanceListPayload) (protocol.AllowanceListResultPayload, error) {
	if c.app == nil {
		return protocol.AllowanceListResultPayload{}, &Error{Code: protocol.CodeUnsupported, Message: "服务端尚未接入会话存储"}
	}
	id := strings.TrimSpace(in.SessionID)
	if id == "" {
		return protocol.AllowanceListResultPayload{}, badRequest("缺少 session_id")
	}
	entries, err := c.app.SessionApprovals(ctx, domain.SessionID(id))
	if err != nil {
		return protocol.AllowanceListResultPayload{}, notFound(err)
	}
	out := protocol.AllowanceListResultPayload{Entries: make([]protocol.AllowanceEntry, 0, len(entries))}
	for _, e := range entries {
		out.Entries = append(out.Entries, protocol.AllowanceEntry{
			Key:       e.Key,
			Label:     e.Label,
			ExpiresAt: e.ExpiresAt.UnixMilli(),
		})
	}
	return out, nil
}

// AllowanceRevoke 撤销一条放行。撤销只影响后续调用，已经批准并执行过的东西
// 不会回滚——这是「收回权限」，不是「撤销历史」。
func (c *Core) AllowanceRevoke(ctx context.Context, p Principal, in protocol.AllowanceRevokePayload) (protocol.AllowanceRevokedPayload, error) {
	if err := c.guardWrite(p, "allowance.revoke"); err != nil {
		return protocol.AllowanceRevokedPayload{}, err
	}
	if c.app == nil {
		return protocol.AllowanceRevokedPayload{}, &Error{Code: protocol.CodeUnsupported, Message: "服务端尚未接入会话存储"}
	}
	id := strings.TrimSpace(in.SessionID)
	if id == "" {
		return protocol.AllowanceRevokedPayload{}, badRequest("缺少 session_id")
	}
	key := strings.TrimSpace(in.Key)
	if key == "" {
		return protocol.AllowanceRevokedPayload{}, badRequest("缺少 key")
	}
	removed, err := c.app.RevokeSessionApproval(ctx, domain.SessionID(id), key)
	if err != nil {
		return protocol.AllowanceRevokedPayload{}, internal(err)
	}
	return protocol.AllowanceRevokedPayload{Key: key, Removed: removed}, nil
}
