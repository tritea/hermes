// reset.go：管理员触发的重置邮件（api.md 第 11 节、ADR-0005）：
// 复用 ticket 03 的找回流程给目标用户本人发信，令牌明文只出现在邮件
// 里的链接片段，管理员永远看不到令牌。
package admin

import (
	"context"
	"errors"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
	servicesaccount "git.podcode.net/podcode/hermes/services/account"
)

// SendResetEmail 给目标用户发重置口令的邮件（ADR-0005：管理员能做的
// 只是触发，改密码必须由用户本人在邮件链接里完成）。复用 account 的
// 找回流程：令牌生成、一次性令牌行、限流与发信全部走同一条业务路径，
// 邮件发到用户邮箱，管理员拿不到任何令牌。目标用户不存在 404；
// 停用用户不发重置信（找回流程的规则），也不写“已发送”的审计。
func (s *Service) SendResetEmail(ctx context.Context, operatorID, targetUserID string) error {
	user, err := s.users.GetUserByID(ctx, targetUserID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return services.NewError(404, model.CodeNotFound, "用户不存在")
		}
		return fmt.Errorf("failed to load target user: %w", err)
	}
	if user.Status != model.UserStatusActive {
		return nil // 停用（或待验证）用户不发重置信：找回流程的恒定路径
	}
	// 找回流程的限流键按 IP 与邮箱：管理员重复点击也会被挡下（429）。
	if err := s.account.ForgotPassword(ctx, servicesaccount.ForgotInput{Email: user.Email}); err != nil {
		return err
	}
	entry := s.newAuditEntry(ctx, operatorID, model.AuditAdminResetEmailSent, model.AuditTargetUser, user.ID,
		map[string]any{"email": user.Email})
	if err := s.audit.Record(ctx, entry); err != nil {
		s.log.Warn("failed to record reset-email audit", "err", err)
	}
	return nil
}
