package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/services"
)

// Login 校验口令并签发令牌。失败路径全部返回稳定错误码：
// 401 invalid_credentials（错码或邮箱不存在）、401 email_not_verified、
// 401 account_disabled；处于退避期返回 429 rate_limited。
// 被退避拦下的尝试也算一次失败：这样延迟才逐次翻倍（system-design 第 6 节）。
func (s *Service) Login(ctx context.Context, in LoginInput) (model.IssuedLogin, error) {
	email := model.NormalizeEmail(in.Email)
	keys := loginKeys(ctx, email)
	if blocked, after := s.blockedBy(keys); blocked {
		for _, key := range keys {
			s.backoff.RecordFailure(key)
		}
		return model.IssuedLogin{}, services.RateLimited(after)
	}
	user, err := s.users.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return model.IssuedLogin{}, s.failUnknownEmail(ctx, in, email, keys)
		}
		return model.IssuedLogin{}, fmt.Errorf("failed to load user: %w", err)
	}
	matched, err := s.hasher.Verify(in.Password, user.PasswordHash)
	if err != nil {
		s.log.Error("failed to verify password hash", "err", err)
		return model.IssuedLogin{}, services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
	if !matched {
		return model.IssuedLogin{}, s.failBadPassword(ctx, user, in, keys)
	}
	switch user.Status {
	case model.UserStatusPending:
		return model.IssuedLogin{}, services.NewError(401, model.CodeEmailNotVerified, "邮箱尚未验证，请先完成验证码校验")
	case model.UserStatusDisabled:
		return model.IssuedLogin{}, services.NewError(401, model.CodeAccountDisabled, "账号已被停用")
	}
	for _, key := range keys {
		s.backoff.Reset(key)
	}
	// 地区检查必须在口令通过且账号 active 之后（票 25）：密码错误时绝不
	// 触发验证码、也不泄露账号所在城市与锁定态。异地登录返回 403 并发送
	// 邮箱验证码，此时尚未签发任何令牌。
	if err := s.checkLoginRegion(ctx, user); err != nil {
		return model.IssuedLogin{}, err
	}
	// 新设备判定在落本次登录记录之前做，否则这条新记录自己就会命中统计
	// （api.md 第 5 节：登录时近 30 天没有相同浏览器标识就发提醒邮件）。
	newDevice := s.IsNewDevice(ctx, user.ID)
	if err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		return s.audit.Record(ctx, s.newAuditEntry(ctx, user.ID, model.AuditAuthLogin, user.ID, nil))
	}); err != nil {
		return model.IssuedLogin{}, err
	}
	issued, err := s.IssueLogin(ctx, user)
	if err != nil {
		return model.IssuedLogin{}, err
	}
	if newDevice {
		s.NotifyNewDevice(ctx, user.Email, s.nowAt())
	}
	return issued, nil
}

// blockedBy 报告任一键是否处于退避期；是则返回最长等待。
func (s *Service) blockedBy(keys []string) (bool, time.Duration) {
	blocked := false
	longest := time.Duration(0)
	for _, key := range keys {
		ok, after := s.backoff.Allow(key)
		if !ok {
			blocked = true
			if after > longest {
				longest = after
			}
		}
	}
	return blocked, longest
}

// failUnknownEmail 处理邮箱不存在：做一次等耗时的空校验拉平回应时间，
// 记失败与审计，返回与错码一致的 401。
func (s *Service) failUnknownEmail(ctx context.Context, in LoginInput, email string, keys []string) error {
	dummy := s.dummyPasswordHash()
	_, _ = s.hasher.Verify(in.Password, dummy) // 结果不用：只为拉平耗时
	for _, key := range keys {
		s.backoff.RecordFailure(key)
	}
	meta := map[string]any{"reason": "unknown_email"}
	if err := s.audit.Record(ctx, s.newAuditEntry(ctx, "", model.AuditAuthLoginFailed, "", meta)); err != nil {
		return err
	}
	return services.NewError(401, model.CodeInvalidCredentials, "邮箱或密码不正确")
}

// failBadPassword 处理口令错误：记失败与审计，返回 401。
func (s *Service) failBadPassword(ctx context.Context, user *model.User, in LoginInput, keys []string) error {
	for _, key := range keys {
		s.backoff.RecordFailure(key)
	}
	meta := map[string]any{"reason": "bad_password"}
	if err := s.audit.Record(ctx, s.newAuditEntry(ctx, user.ID, model.AuditAuthLoginFailed, user.ID, meta)); err != nil {
		return err
	}
	return services.NewError(401, model.CodeInvalidCredentials, "邮箱或密码不正确")
}

// loginKeys 返回这次登录的两个退避键：用户与地址分别计数。
// 地址从 context 取（pkg/contextx）。
func loginKeys(ctx context.Context, email string) []string {
	return []string{"login:email:" + email, "login:ip:" + contextx.IP(ctx)}
}

// dummyPasswordHash 惰性生成一次未知邮箱用的校验目标。
func (s *Service) dummyPasswordHash() string {
	s.dummyOnce.Do(func() {
		hash, err := s.hasher.Hash("hermes:login:void:timing-equalizer")
		if err != nil {
			s.log.Error("failed to build dummy hash", "err", err)
			return
		}
		s.dummyHash = hash
	})
	return s.dummyHash
}
