// 高危操作邮箱二次验证的邮件渲染与发送（票 26）。发信失败只进日志：
// 验证码明文只出现在邮件里，绝不写日志。
package auth

import (
	"context"
	"time"

	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/mail"
)

// sendStepUpCode 发验证码邮件；发信失败只进日志，不把验证码写进日志。
func (s *Service) sendStepUpCode(ctx context.Context, to, code string, now time.Time) {
	if s.mail == nil {
		s.log.Warn("step-up code generated but no mail sender is configured")
		return
	}
	body, err := mail.RenderStepUpCode(mail.StepUpCodeData{
		Code:        code,
		Purpose:     "远程操作、批准权限、创建接入码或修改密码",
		Time:        now.UTC().Format(time.RFC3339),
		IP:          contextx.IP(ctx),
		UserAgent:   contextx.UserAgent(ctx),
		TTLMinutes:  int((s.stepUp.CodeTTL + time.Minute - 1) / time.Minute),
		MaxAttempts: s.stepUp.MaxAttempts,
	})
	if err != nil {
		s.log.Error("failed to render step-up code mail", "err", err)
		return
	}
	if err := s.mail.Send(ctx, mail.Message{To: to, Subject: mail.SubjectStepUpCode, Body: body}); err != nil {
		s.log.Error("failed to send step-up code mail", "to", to, "err", err)
	}
}

// sendStepUpLocked 发安全告警邮件；发信失败只进日志。
func (s *Service) sendStepUpLocked(ctx context.Context, to string, now time.Time) {
	if s.mail == nil {
		return
	}
	body, err := mail.RenderStepUpLocked(mail.StepUpLockedData{
		Time:        now.UTC().Format(time.RFC3339),
		IP:          contextx.IP(ctx),
		UserAgent:   contextx.UserAgent(ctx),
		MaxAttempts: s.stepUp.MaxAttempts,
		LockMinutes: int((s.stepUp.LockDuration + time.Minute - 1) / time.Minute),
	})
	if err != nil {
		s.log.Error("failed to render step-up locked mail", "err", err)
		return
	}
	if err := s.mail.Send(ctx, mail.Message{To: to, Subject: mail.SubjectStepUpLocked, Body: body}); err != nil {
		s.log.Error("failed to send step-up locked mail", "to", to, "err", err)
	}
}
