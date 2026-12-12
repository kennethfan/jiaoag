package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/kennethfan/jiaoag/internal/domain"
	"github.com/kennethfan/jiaoag/internal/store"
)

// SessionApprovals 返回会话内仍然有效的放行，供 /allow 面板。
//
// 先确认会话存在：不然对一个打错的 id 会安静地返回空列表，看起来像
// 「什么都没放行」，实际是查错了对象。
func (a *App) SessionApprovals(ctx context.Context, sessionID domain.SessionID) ([]store.SessionApprovalEntry, error) {
	if !sessionID.Valid() {
		return nil, fmt.Errorf("app: 会话 id 为空")
	}
	if _, err := a.store.GetSession(ctx, sessionID); err != nil {
		return nil, err
	}
	return a.store.ListSessionApprovals(ctx, string(sessionID), domain.Now())
}

// RevokeSessionApproval 撤销一条放行，返回是否命中。
func (a *App) RevokeSessionApproval(ctx context.Context, sessionID domain.SessionID, key string) (bool, error) {
	if !sessionID.Valid() {
		return false, fmt.Errorf("app: 会话 id 为空")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return false, fmt.Errorf("app: 放行键为空")
	}
	return a.store.DeleteSessionApproval(ctx, string(sessionID), key)
}
