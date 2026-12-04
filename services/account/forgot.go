package account

import (
	"context"
	"errors"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/services"
)

// ForgotPassword 处理找回密码的请求侧：给存在的、可登录的用户发重置链接。
// 回应恒定（api.md 第 5 节）：限流按键先于用户查询，不存在的邮箱消耗
// 同样的配额、得到同样的 202。令牌明文只出现在邮件里的链接片段
// （api.md 第 5 节：令牌放在 URL 片段），库中只存 SHA-256。
// 重置的执行（校验令牌、改口令、下线全部登录）见同包 reset.go。
func (s *Service) ForgotPassword(ctx context.Context, in ForgotInput) error {
	email, err := normalizeAndValidateEmail(in.Email)
	if err != nil {
		return err
	}
	ip := contextx.IP(ctx)
	if ok, after := s.forgotIP.Allow("forgot:ip:" + ip); !ok {
		return services.RateLimited(after)
	}
	if ok, after := s.forgotEmail.Allow("forgot:email:" + email); !ok {
		return services.RateLimited(after)
	}
	user, err := s.users.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil // 恒定回应
		}
		return fmt.Errorf("failed to load user: %w", err)
	}
	if user.Status != model.UserStatusActive {
		return nil // 待验证用户走验证码路径；停用用户不发重置信
	}
	plain, tokenHash, err := crypto.NewToken(32)
	if err != nil {
		s.log.Error("failed to generate reset token", "err", err)
		return services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
	now := s.nowAt()
	err = s.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.users.CreatePasswordReset(ctx, &model.PasswordReset{
			ID:        newID(),
			UserID:    user.ID,
			TokenHash: tokenHash,
			ExpiresAt: now.Add(ResetTokenTTL),
			CreatedAt: now,
			CreatedIP: ip,
		}); err != nil {
			return err
		}
		return s.audit.Record(ctx, s.newAuditEntry(ctx, user.ID, model.AuditAuthPasswordResetRequested, user.ID, nil))
	})
	if err != nil {
		return err
	}
	s.sendResetMail(ctx, email, s.resetLink(plain))
	return nil
}

// resetLink 拼重置链接：<public_url>/reset-password#token=<令牌>。
func (s *Service) resetLink(token string) string {
	return s.publicURL + "/reset-password#token=" + token
}

// sendResetMail 发重置口令邮件；失败只进日志，回应保持恒定。
func (s *Service) sendResetMail(ctx context.Context, to, link string) {
	body, err := mail.RenderPasswordReset(link, ResetTokenTTL)
	if err != nil {
		s.log.Error("failed to render reset mail", "err", err)
		return
	}
	err = s.mail.Send(ctx, mail.Message{
		To:      to,
		Subject: mail.SubjectPasswordReset,
		Body:    body,
	})
	if err != nil {
		s.log.Error("failed to send reset mail", "to", to, "err", err)
	}
}
