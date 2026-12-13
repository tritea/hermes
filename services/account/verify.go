package account

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// 验证码错误：错码、过期、已用、超次都是这一类，参数不合法语义。
func invalidCode(message string) *services.Error {
	return services.NewError(400, model.CodeValidationFailed, message)
}

// VerifyEmail 校验验证码并把用户激活为 active，然后直接登录返回令牌
// （api.md 第 5 节：verify-email 验证后直接登录）。
// 消费验证码、激活用户、审计与登录发行在同一个事务里完成。
func (s *Service) VerifyEmail(ctx context.Context, in VerifyInput) (model.IssuedLogin, error) {
	email, err := normalizeAndValidateEmail(in.Email)
	if err != nil {
		return model.IssuedLogin{}, err
	}
	if in.Code == "" {
		return model.IssuedLogin{}, services.ValidationError([]model.FieldIssue{{Field: "code", Rule: "required"}})
	}
	user, err := s.users.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			// 与错码同一回应，不泄露邮箱是否存在。
			return model.IssuedLogin{}, invalidCode("验证码不正确或已过期")
		}
		return model.IssuedLogin{}, fmt.Errorf("failed to load user: %w", err)
	}
	if !user.IsActivateable() {
		switch user.Status {
		case model.UserStatusActive:
			return model.IssuedLogin{}, services.NewError(409, model.CodeConflict,
				"账号已激活，请直接登录")
		case model.UserStatusDisabled:
			return model.IssuedLogin{}, services.NewError(401, model.CodeAccountDisabled,
				"账号已被停用")
		}
	}
	code, err := s.users.LatestEmailCodeByUser(ctx, user.ID, model.EmailCodePurposeVerifyEmail)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return model.IssuedLogin{}, invalidCode("验证码不正确或已过期")
		}
		return model.IssuedLogin{}, fmt.Errorf("failed to load email code: %w", err)
	}
	now := s.nowAt()
	if message := codeProblem(code, now); message != "" {
		return model.IssuedLogin{}, invalidCode(message)
	}
	matched, err := s.hasher.Verify(in.Code, code.CodeHash)
	if err != nil {
		// 记录损坏：不泄露内部细节，按内部错误处理。
		s.log.Error("failed to verify email code hash", "err", err)
		return model.IssuedLogin{}, services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
	if !matched {
		return model.IssuedLogin{}, s.registerFailedAttempt(ctx, user, code)
	}
	return s.activateAndLogin(ctx, user, code, now)
}

// codeProblem 返回验证码的“预备失败”说明：已消费、已过期或尝试超限。
// 空串表示还可以尝试比对。
func codeProblem(code *model.EmailCode, now time.Time) string {
	if code.ConsumedAt != nil {
		return "验证码已使用，请重新获取"
	}
	if now.After(code.ExpiresAt) {
		return "验证码已过期，请重新获取"
	}
	if code.Attempts >= CodeMaxAttempts {
		return "错误次数过多，请重新获取验证码"
	}
	return ""
}

// registerFailedAttempt 记一次错码尝试；满 5 次时把验证码烧掉。
func (s *Service) registerFailedAttempt(ctx context.Context, user *model.User, code *model.EmailCode) error {
	attempts, err := s.users.BumpEmailCodeAttempts(ctx, user.ID, code.ID, model.EmailCodePurposeVerifyEmail)
	if err != nil {
		return fmt.Errorf("failed to bump code attempts: %w", err)
	}
	if attempts >= CodeMaxAttempts {
		_, _ = s.users.ConsumeEmailCodeByID(ctx, user.ID, code.ID, model.EmailCodePurposeVerifyEmail, s.nowAt())
		return invalidCode("错误次数过多，请重新获取验证码")
	}
	return invalidCode("验证码不正确")
}

// activateAndLogin 消费验证码、激活用户、写审计并直接登录，同一事务。
// 审计里的客户地址从 context 取（pkg/contextx）。
func (s *Service) activateAndLogin(ctx context.Context, user *model.User, code *model.EmailCode, now time.Time) (model.IssuedLogin, error) {
	var issued model.IssuedLogin
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		consumed, err := s.users.ConsumeEmailCodeByID(ctx, user.ID, code.ID, model.EmailCodePurposeVerifyEmail, now)
		if err != nil {
			return err
		}
		if !consumed {
			// 并发下另一处已经用掉这个验证码。
			return invalidCode("验证码已使用，请重新获取")
		}
		if err := s.users.ActivateUserByID(ctx, user.ID, now); err != nil {
			return err
		}
		if err := s.audit.Record(ctx, s.newAuditEntry(ctx, user.ID, model.AuditUserVerifyEmail, user.ID, nil)); err != nil {
			return err
		}
		// 登录与用户视图要用激活后的状态：不改入参，复制一份再改。
		activated := *user
		activated.Status = model.UserStatusActive
		activated.EmailVerifiedAt = &now
		issued, err = s.issuer.IssueLogin(ctx, &activated)
		return err
	})
	if err != nil {
		var e *services.Error
		if errors.As(err, &e) {
			return model.IssuedLogin{}, e
		}
		return model.IssuedLogin{}, fmt.Errorf("failed to activate and login: %w", err)
	}
	return issued, nil
}
