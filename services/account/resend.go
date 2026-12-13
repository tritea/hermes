package account

import (
	"context"
	"errors"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// ResendCode 重发验证码。回应恒定：不管邮箱是否存在、用户是否待验证，
// 受限就 429，不受限就 202——对不存在的邮箱也按同样的键消耗限流配额，
// 避免从回应差异探测邮箱（api.md 第 5 节）。发信只发生在
// “邮箱存在且用户待验证”时；失败进日志，回应不变。
func (s *Service) ResendCode(ctx context.Context, in ResendInput) error {
	email, err := normalizeAndValidateEmail(in.Email)
	if err != nil {
		return err
	}
	if ok, after := s.resendCool.Allow("resend:cooldown:" + email); !ok {
		return services.RateLimited(after)
	}
	if ok, after := s.resendDaily.Allow("resend:daily:" + email); !ok {
		return services.RateLimited(after)
	}
	user, err := s.users.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil // 恒定回应
		}
		return fmt.Errorf("failed to load user: %w", err)
	}
	if !user.IsActivateable() {
		return nil // 已激活或已停用：没有可重发的验证码
	}
	code, err := s.newCode()
	if err != nil {
		return err
	}
	codeHash, err := s.hashPassword(code)
	if err != nil {
		return err
	}
	now := s.nowAt()
	err = s.tx.WithinTx(ctx, func(ctx context.Context) error {
		// 旧码立即作废：同一时刻只有一个有效验证码。
		if err := s.users.ConsumeEmailCodesOf(ctx, user.ID, model.EmailCodePurposeVerifyEmail, now); err != nil {
			return err
		}
		return s.users.CreateEmailCode(ctx, &model.EmailCode{
			ID:        newID(),
			UserID:    user.ID,
			CodeHash:  codeHash,
			Purpose:   model.EmailCodePurposeVerifyEmail,
			ExpiresAt: now.Add(CodeTTL),
			CreatedAt: now,
		})
	})
	if err != nil {
		return err
	}
	s.sendCodeMail(ctx, email, code)
	return nil
}
