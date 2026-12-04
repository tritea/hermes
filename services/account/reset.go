package account

import (
	"context"
	"errors"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/services"
)

// ResetInput 是重置口令请求：令牌来自邮件链接的片段（api.md 第 5 节）。
// 客户地址从 context 取（pkg/contextx），不作为显式参数。
type ResetInput struct {
	Token       string
	NewPassword string
}

// invalidResetToken 是令牌侧的统一失败：无效、过期与已用同回应，不区分细节。
func invalidResetToken() error {
	return services.NewError(400, model.CodeValidationFailed, "重置链接无效或已过期")
}

// ResetPassword 执行找回密码的落地一侧：校验一次性令牌（30 分钟、单次使用）、
// 落新口令、吊销全部登录并审计 auth.password_reset（system-design 3.7）。
func (s *Service) ResetPassword(ctx context.Context, in ResetInput) error {
	if in.Token == "" {
		return services.ValidationError([]model.FieldIssue{{Field: "token", Rule: "required"}})
	}
	reset, err := s.users.GetPasswordResetByTokenHash(ctx, crypto.HashToken(in.Token))
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return invalidResetToken()
		}
		return fmt.Errorf("failed to load password reset: %w", err)
	}
	now := s.nowAt()
	if now.After(reset.ExpiresAt) {
		return invalidResetToken()
	}
	user, err := s.users.GetUserByID(ctx, reset.UserID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return invalidResetToken()
		}
		return fmt.Errorf("failed to load user: %w", err)
	}
	if user.Status != model.UserStatusActive {
		return invalidResetToken()
	}
	if err := validatePassword(in.NewPassword, user.Email); err != nil {
		return err
	}
	hash, err := s.hashPassword(in.NewPassword)
	if err != nil {
		return err
	}
	err = s.tx.WithinTx(ctx, func(ctx context.Context) error {
		// 一次性消费在事务里带条件落库：已用或并发下被抢走的令牌在这里拦下。
		consumed, err := s.users.ConsumePasswordResetByID(ctx, user.ID, reset.ID, now)
		if err != nil {
			return err
		}
		if !consumed {
			return invalidResetToken()
		}
		if err := s.users.UpdateUserPasswordByID(ctx, user.ID, hash, now); err != nil {
			return err
		}
		if _, err := s.users.RevokeLoginSessionsOf(ctx, user.ID, "", model.SessionRevokePasswordReset, now); err != nil {
			return err
		}
		return s.audit.Record(ctx, s.newAuditEntry(ctx, user.ID, model.AuditAuthPasswordReset, user.ID, nil))
	})
	if err != nil {
		var e *services.Error
		if errors.As(err, &e) {
			return e
		}
		return fmt.Errorf("failed to reset password: %w", err)
	}
	return nil
}
