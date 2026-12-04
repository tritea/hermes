package auth

import (
	"context"
	"errors"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/services"
)

// Logout 吊销 refresh token 指向的那一条登录（api.md 第 5 节：只下线这一个）。
// 令牌不存在或已吊销时同样成功：退出是幂等的，不向调用方泄露令牌是否存在。
func (s *Service) Logout(ctx context.Context, refreshToken string) error {
	if refreshToken == "" {
		return services.ValidationError([]model.FieldIssue{{Field: "refresh_token", Rule: "required"}})
	}
	hash := crypto.HashToken(refreshToken)
	session, err := s.sessions.GetLoginSessionByRefreshHash(ctx, hash)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil // 幂等：没有这条登录就无事可做
		}
		return fmt.Errorf("failed to load login session: %w", err)
	}
	if session.RevokedAt != nil {
		return nil // 已下线，幂等成功
	}
	err = s.tx.WithinTx(ctx, func(ctx context.Context) error {
		ok, err := s.sessions.RevokeLoginSessionByID(ctx, session.UserID, session.ID, model.SessionRevokeLogout, s.nowAt())
		if err != nil {
			return err
		}
		if !ok {
			return nil // 并发下已被吊销：仍按成功处理，不重复审计
		}
		return s.audit.Record(ctx, s.newAuditEntry(ctx, session.UserID, model.AuditAuthLogout, session.UserID, nil))
	})
	if err != nil {
		return fmt.Errorf("failed to logout: %w", err)
	}
	return nil
}
