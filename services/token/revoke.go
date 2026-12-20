package token

import (
	"context"
	"errors"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// Revoke 吊销属主的一条 Token 并审计 token.revoked。按属主条件先取再
// 条件吊销：目标不存在、不属于当前用户或已被吊销都按 404 回应
// （api.md 第 1 节；已吊销的再撤销与未知 ID 同回应，不泄露状态）。
// 吊销立即生效：之后用这条 Token 上报 hook 事件一律 401。
func (s *Service) Revoke(ctx context.Context, userID, tokenID string) error {
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		if _, err := s.tokens.GetAPITokenByID(ctx, userID, tokenID); err != nil {
			if errors.Is(err, model.ErrNotFound) {
				return errNotFound
			}
			return err
		}
		ok, err := s.tokens.RevokeAPITokenByID(ctx, userID, tokenID, s.nowAt())
		if err != nil {
			return err
		}
		if !ok {
			// 并发下刚被吊销：与已知状态合并为 404。
			return errNotFound
		}
		return s.audit.Record(ctx, s.newAuditEntry(ctx, userID, model.AuditTokenRevoked, tokenID, nil))
	})
	if err != nil {
		if errors.Is(err, errNotFound) {
			return services.NewError(404, model.CodeNotFound, "Token 不存在，或不属于当前用户")
		}
		return fmt.Errorf("failed to revoke api token: %w", err)
	}
	// 提交后通知登记方（票 68 审查第 7 条：清理该令牌的扫描快照）。
	if s.onRevoked != nil {
		s.onRevoked(tokenID)
	}
	return nil
}
