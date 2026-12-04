package auth

import (
	"context"
	"time"

	"git.podcode.net/podcode/hermes/pkg/contextx"

	"git.podcode.net/podcode/hermes/pkg/mail"
)

// IsNewDevice 报告这次登录是否来自新设备：近 NewDeviceWindow 内没有相同
// 浏览器标识的登录记录（system-design 3.7）。浏览器标识从 context 取
// （pkg/contextx）。必须在落本次登录记录之前调用，否则这条新记录自己
// 就会命中统计。查询失败按已知设备处理：宁漏勿误。
func (s *Service) IsNewDevice(ctx context.Context, userID string) bool {
	count, err := s.sessions.CountLoginSessionsByUserAgentSince(ctx, userID, contextx.UserAgent(ctx), s.nowAt().Add(-NewDeviceWindow))
	if err != nil {
		s.log.Error("failed to count device logins", "err", err)
		return false
	}
	return count == 0
}

// NotifyNewDevice 发新设备登录提醒邮件；客户地址与浏览器标识从 context
// 取（pkg/contextx）。Mail 为 nil 或发信失败都只进日志，不影响登录回应。
func (s *Service) NotifyNewDevice(ctx context.Context, to string, at time.Time) {
	ip, userAgent := contextx.IP(ctx), contextx.UserAgent(ctx)
	if s.mail == nil {
		return
	}
	body, err := mail.RenderNewDeviceLogin(at, ip, userAgent)
	if err != nil {
		s.log.Error("failed to render new-device notice", "err", err)
		return
	}
	if err := s.mail.Send(ctx, mail.Message{To: to, Subject: mail.SubjectNewDeviceLogin, Body: body}); err != nil {
		s.log.Error("failed to send new-device notice", "to", to, "err", err)
	}
}

// sendReuseNotice 发重放提醒邮件；Mail 为 nil 或发信失败都只进日志。
func (s *Service) sendReuseNotice(ctx context.Context, to string) {
	if s.mail == nil {
		return
	}
	body, err := mail.RenderRefreshReuse(s.nowAt())
	if err != nil {
		s.log.Error("failed to render reuse notice", "err", err)
		return
	}
	if err := s.mail.Send(ctx, mail.Message{To: to, Subject: mail.SubjectRefreshReuse, Body: body}); err != nil {
		s.log.Error("failed to send reuse notice", "to", to, "err", err)
	}
}
