package auth

import (
	"context"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// ListSessions 列出属主仍在有效的登录（api.md 第 5 节），IsCurrent 标出
// 调用方正在用的这一条。
func (s *Service) ListSessions(ctx context.Context, userID, currentSessionID string) ([]model.SessionSummary, error) {
	rows, err := s.sessions.ListLoginSessionsByUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to list sessions: %w", err)
	}
	out := make([]model.SessionSummary, 0, len(rows))
	for _, row := range rows {
		out = append(out, model.SessionSummary{
			ID:         row.ID,
			UserAgent:  row.UserAgent,
			IP:         row.IP,
			CreatedAt:  row.CreatedAt,
			LastSeenAt: row.LastSeenAt,
			IsCurrent:  row.ID == currentSessionID,
		})
	}
	return out, nil
}

// RevokeSession 下线属主的另一条登录并审计 auth.session_revoked（客户地址
// 从 context 取，pkg/contextx）。下线当前登录应走退出接口，返回 409 conflict；
// 目标不存在或不属于当前用户按 404 处理（api.md 第 1 节）。
func (s *Service) RevokeSession(ctx context.Context, userID, currentSessionID, targetID string) error {
	if targetID == currentSessionID {
		return services.NewError(409, model.CodeConflict, "不能下线当前登录，请使用退出登录")
	}
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		ok, err := s.sessions.RevokeLoginSessionByID(ctx, userID, targetID, model.SessionRevokeRevoked, s.nowAt())
		if err != nil {
			return err
		}
		if !ok {
			return errNotFound
		}
		return s.audit.Record(ctx, s.newAuditEntry(ctx, userID, model.AuditAuthSessionRevoked, userID, map[string]any{
			"session_id": targetID,
		}))
	})
	if err != nil {
		if err == errNotFound {
			return services.NewError(404, model.CodeNotFound, "登录不存在，或不属于当前用户")
		}
		return fmt.Errorf("failed to revoke session: %w", err)
	}
	return nil
}
