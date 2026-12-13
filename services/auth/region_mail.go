// 异地登录地区守卫（票 25）的邮件渲染与发送。发信失败只进日志：
// 验证码明文只出现在邮件里，绝不写日志。
package auth

import (
	"context"
	"time"

	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/mail"
)

// sendRegionCode 发异地登录验证码邮件；发信失败只进日志。
func (s *Service) sendRegionCode(ctx context.Context, to, code, fromRegion, toRegion string, now time.Time) {
	if s.mail == nil {
		s.log.Warn("login region code generated but no mail sender is configured")
		return
	}
	body, err := mail.RenderLoginRegionCode(mail.LoginRegionCodeData{
		Code:        code,
		FromRegion:  fromRegion,
		ToRegion:    toRegion,
		IP:          contextx.IP(ctx),
		UserAgent:   contextx.UserAgent(ctx),
		Time:        now.UTC().Format(time.RFC3339),
		TTLMinutes:  minutesCeil(s.region.CodeTTL),
		MaxAttempts: s.region.MaxAttempts,
	})
	if err != nil {
		s.log.Error("failed to render login region code mail", "err", err)
		return
	}
	if err := s.mail.Send(ctx, mail.Message{To: to, Subject: mail.SubjectLoginRegionCode, Body: body}); err != nil {
		s.log.Error("failed to send login region code mail", "to", to, "err", err)
	}
}

// sendRegionLocked 发异地登录锁定告警邮件；发信失败只进日志。
func (s *Service) sendRegionLocked(ctx context.Context, to, fromRegion, toRegion string, now time.Time) {
	if s.mail == nil {
		return
	}
	body, err := mail.RenderLoginRegionLocked(mail.LoginRegionLockedData{
		Time:        now.UTC().Format(time.RFC3339),
		IP:          contextx.IP(ctx),
		UserAgent:   contextx.UserAgent(ctx),
		FromRegion:  fromRegion,
		ToRegion:    toRegion,
		MaxAttempts: s.region.MaxAttempts,
		LockMinutes: minutesCeil(s.region.LockDuration),
	})
	if err != nil {
		s.log.Error("failed to render login region locked mail", "err", err)
		return
	}
	if err := s.mail.Send(ctx, mail.Message{To: to, Subject: mail.SubjectLoginRegionLocked, Body: body}); err != nil {
		s.log.Error("failed to send login region locked mail", "to", to, "err", err)
	}
}

// sendRegionChanged 发“登录地区已变更，其他设备已下线”通知；发信失败只进日志。
func (s *Service) sendRegionChanged(ctx context.Context, to, fromRegion, toRegion string, now time.Time) {
	if s.mail == nil {
		return
	}
	body, err := mail.RenderLoginRegionChanged(mail.LoginRegionChangedData{
		Time:       now.UTC().Format(time.RFC3339),
		IP:         contextx.IP(ctx),
		UserAgent:  contextx.UserAgent(ctx),
		FromRegion: fromRegion,
		ToRegion:   toRegion,
	})
	if err != nil {
		s.log.Error("failed to render login region changed mail", "err", err)
		return
	}
	if err := s.mail.Send(ctx, mail.Message{To: to, Subject: mail.SubjectLoginRegionChanged, Body: body}); err != nil {
		s.log.Error("failed to send login region changed mail", "to", to, "err", err)
	}
}

// minutesCeil 把时长折算成向上取整的整数分钟，供模板显示。
func minutesCeil(d time.Duration) int {
	minutes := int((d + time.Minute - 1) / time.Minute)
	if minutes < 1 {
		minutes = 1
	}
	return minutes
}
