// 异地登录地区守卫（票 25，security-design §5 C1）。
//
// 每个账号只保留一个可信地区（默认城市级）。登录时先验口令、确认账号
// active，之后才做地区检查——密码错误时绝不泄露账号所在城市或锁定态。
// 内网/回环地址直接放行且不覆盖可信地区；首次公网登录记录初始地区；
// 跨地区登录不发令牌，先发 6 位邮箱验证码（复用票 26 的 email_codes 表，
// purpose=login_region）。验证通过后直接替换可信地区、吊销该账号全部
// 其他登录（reason=region_changed）、签发新令牌，并把新登录会话标记为
// 已通过票 26 的高危操作解锁（邮箱刚刚验证过）。连续输错达到上限时
// 烧毁验证码并锁定登录一段时间。
//
// 安全降级：没有配置地区库、加载失败或没有发信渠道时，装配层把守卫关闭
// 并打 WARN——绝不把用户锁在门外。
package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/geoip"
	"git.podcode.net/podcode/hermes/services"
)

// 异地登录验证的默认值与限流阈值。
const (
	// RegionChallengeTTL 是挑战令牌的固定有效期：验证码本身 10 分钟有效，
	// 挑战与它同步。
	RegionChallengeTTL = 10 * time.Minute
	// RegionFailWindow 是“连续失败”的滚动窗口：超过这个窗口的旧失败不再
	// 累计（与票 26 的 StepUpFailWindow 同一语义）。
	RegionFailWindow = 10 * time.Minute
	// 每地址上限，与现有认证端点同一量级。
	RegionRequestsPerIPPerHour = 10
	RegionVerifiesPerIPPerHour = 30

	defaultRegionCodeTTL        = 10 * time.Minute
	defaultRegionResendCooldown = 60 * time.Second
	defaultRegionMaxAttempts    = 5
	defaultRegionLockDuration   = 30 * time.Minute
)

// normalizeRegionGuardConfig 给零值兜底：配置解析与测试装配都可能只给
// Enabled，不能把零值当成“立即过期”或“立即锁定”。
func normalizeRegionGuardConfig(cfg RegionGuardConfig) RegionGuardConfig {
	if cfg.CodeTTL <= 0 {
		cfg.CodeTTL = defaultRegionCodeTTL
	}
	if cfg.ResendCooldown <= 0 {
		cfg.ResendCooldown = defaultRegionResendCooldown
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = defaultRegionMaxAttempts
	}
	if cfg.LockDuration <= 0 {
		cfg.LockDuration = defaultRegionLockDuration
	}
	return cfg
}

// RegionGuardEnabled 报告地区守卫是否生效（供装配层测试与状态检查）。
func (s *Service) RegionGuardEnabled() bool {
	return s.region.Enabled && s.geoIP != nil
}

// Close 释放地区解析器的数据库句柄。服务没有可关闭资源时返回 nil。
func (s *Service) Close() error {
	closer, ok := s.geoIP.(interface{ Close() error })
	if !ok {
		return nil
	}
	return closer.Close()
}

// checkLoginRegion 在口令已通过、账号为 active 之后执行地区检查。返回
// nil 表示放行；返回业务错误表示必须中断登录（429 锁定 / 403 需要验证）。
func (s *Service) checkLoginRegion(ctx context.Context, user *model.User) error {
	if !s.RegionGuardEnabled() {
		return nil
	}
	ip := contextx.IP(ctx)
	// 内网/回环（含无法解析的地址）直接放行，绝不覆盖可信地区。
	if geoip.IsPrivateOrLoopback(ip) {
		return nil
	}
	now := s.nowAt()
	if err := s.clearExpiredRegionLock(ctx, user, now); err != nil {
		return err
	}
	if user.RegionLockedUntil != nil && user.RegionLockedUntil.After(now) {
		return regionLockedError(user.RegionLockedUntil.Sub(now))
	}
	region, err := s.geoIP.Lookup(ip)
	if err != nil {
		// 数据库临时故障时放行本次登录：守卫是加固项，不能反过来锁死用户。
		s.log.Warn("geoip lookup failed; login region guard bypassed for this attempt",
			"ip", ip, "err", err)
		return nil
	}
	if region.Key == "" {
		region.Key = geoip.UnknownKey
	}
	if region.Key == user.TrustedRegion {
		return nil
	}
	if user.TrustedRegion == "" && region.Key != geoip.UnknownKey {
		// 首次公网登录：记录初始地区并放行。
		if err := s.users.SetUserTrustedRegion(ctx, user.ID, region.Key, region.Label, now); err != nil {
			return err
		}
		return nil
	}
	return s.startRegionChallenge(ctx, user, region, now)
}

// startRegionChallenge 发验证码并返回 403 region_verification_required，
// meta 带挑战令牌与原/新地区。绝不把验证码放进响应。
//
// 发码同样受 resend_cooldown 约束：冷却期内重复登录不重发验证码、不重复
// 发信，只把 meta.cooldown_seconds 收窄成剩余秒数（旧码继续可用）。
func (s *Service) startRegionChallenge(ctx context.Context, user *model.User, region geoip.Region, now time.Time) error {
	cooldown := s.region.ResendCooldown
	reuse := false
	if latest, err := s.users.LatestEmailCodeByUser(ctx, user.ID, model.EmailCodePurposeLoginRegion); err == nil {
		elapsed := now.Sub(latest.CreatedAt)
		reusable := latest.ConsumedAt == nil && latest.Attempts < s.region.MaxAttempts && now.Before(latest.ExpiresAt)
		if reusable && elapsed < s.region.ResendCooldown {
			reuse = true
			cooldown = s.region.ResendCooldown - elapsed
		}
	} else if !errors.Is(err, model.ErrNotFound) {
		return fmt.Errorf("failed to load login region code: %w", err)
	}
	if !reuse {
		if err := s.issueRegionCode(ctx, user, region, now, false); err != nil {
			return err
		}
	}
	payload := regionChallengePayload{
		ID:          newID(),
		UserID:      user.ID,
		RegionKey:   region.Key,
		RegionLabel: region.Label,
		IP:          contextx.IP(ctx),
		ExpiresAt:   now.Add(RegionChallengeTTL).Unix(),
	}
	token, err := s.signRegionChallenge(payload)
	if err != nil {
		return services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
	return regionVerificationRequired(token, regionFromLabel(user), region.Label, cooldown)
}

// issueRegionCode 生成 6 位验证码、落库并发送邮件。新码落库前把该用户
// 上一条未用的 login_region 验证码作废（与票 26 的重发语义一致）。
func (s *Service) issueRegionCode(ctx context.Context, user *model.User, region geoip.Region, now time.Time, resend bool) error {
	code, err := crypto.NewNumericCode(StepUpCodeDigits)
	if err != nil {
		return services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
	codeHash, err := s.hasher.Hash(code)
	if err != nil {
		s.log.Error("failed to hash login region code", "err", err)
		return services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
	fromLabel := regionFromLabel(user)
	err = s.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.users.ConsumeEmailCodesOf(ctx, user.ID, model.EmailCodePurposeLoginRegion, now); err != nil {
			return err
		}
		if err := s.users.CreateEmailCode(ctx, &model.EmailCode{
			ID:        newID(),
			UserID:    user.ID,
			CodeHash:  codeHash,
			Purpose:   model.EmailCodePurposeLoginRegion,
			ExpiresAt: now.Add(s.region.CodeTTL),
			CreatedAt: now,
		}); err != nil {
			return err
		}
		return s.audit.Record(ctx, s.newAuditEntry(ctx, user.ID, model.AuditAuthRegionChallenge, user.ID,
			map[string]any{
				"from_region": fromLabel,
				"to_region":   region.Label,
				"region_key":  region.Key,
				"ip":          contextx.IP(ctx),
				"resend":      resend,
			}))
	})
	if err != nil {
		return fmt.Errorf("failed to issue login region code: %w", err)
	}
	s.sendRegionCode(ctx, user.Email, code, fromLabel, region.Label, now)
	return nil
}

// VerifyRegion 校验异地登录验证码。错码累计失败次数，达到上限时烧毁
// 验证码、锁定登录并发安全告警邮件；正确时在同一事务里消费验证码、替换
// 可信地区、吊销其他登录、签发新令牌并给新登录授予票 26 的解锁态。
func (s *Service) VerifyRegion(ctx context.Context, challengeToken, code string) (model.IssuedLogin, error) {
	if !s.RegionGuardEnabled() {
		return model.IssuedLogin{}, regionDisabledError()
	}
	if ok, after := s.regionVIP.Allow("region:verify:ip:" + contextx.IP(ctx)); !ok {
		return model.IssuedLogin{}, services.RateLimited(after)
	}
	if code == "" {
		return model.IssuedLogin{}, services.ValidationError([]model.FieldIssue{{Field: "code", Rule: "required"}})
	}
	challenge, err := s.parseRegionChallenge(ctx, challengeToken)
	if err != nil {
		return model.IssuedLogin{}, err
	}
	user, err := s.users.GetUserByID(ctx, challenge.UserID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return model.IssuedLogin{}, authRejected()
		}
		return model.IssuedLogin{}, fmt.Errorf("failed to load user: %w", err)
	}
	if user.Status != model.UserStatusActive {
		return model.IssuedLogin{}, services.NewError(401, model.CodeAccountDisabled, "账号已被停用")
	}
	now := s.nowAt()
	if err := s.clearExpiredRegionLock(ctx, user, now); err != nil {
		return model.IssuedLogin{}, err
	}
	if user.RegionLockedUntil != nil && user.RegionLockedUntil.After(now) {
		return model.IssuedLogin{}, regionLockedError(user.RegionLockedUntil.Sub(now))
	}
	row, err := s.users.LatestEmailCodeByUser(ctx, user.ID, model.EmailCodePurposeLoginRegion)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return model.IssuedLogin{}, regionChallengeInvalid("验证码不正确或已过期，请重新登录")
		}
		return model.IssuedLogin{}, fmt.Errorf("failed to load login region code: %w", err)
	}
	// 失败窗口滑走：只统计最近 10 分钟内的连续失败。
	if user.RegionFailCount > 0 && now.Sub(row.CreatedAt) >= RegionFailWindow {
		if err := s.users.ResetUserRegion(ctx, user.ID, now); err != nil {
			return model.IssuedLogin{}, err
		}
		user.RegionFailCount = 0
		user.RegionLockedUntil = nil
	}
	if row.ConsumedAt != nil || now.After(row.ExpiresAt) || row.Attempts >= s.region.MaxAttempts {
		return model.IssuedLogin{}, regionChallengeInvalid("验证码已使用或已过期，请重新获取")
	}
	matched, err := s.hasher.Verify(code, row.CodeHash)
	if err != nil {
		s.log.Error("failed to verify login region code hash", "err", err)
		return model.IssuedLogin{}, services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
	if !matched {
		return model.IssuedLogin{}, s.registerRegionFailure(ctx, user, challenge, row, now)
	}
	fromLabel := regionFromLabel(user)
	toLabel := challenge.RegionLabel
	if toLabel == "" {
		toLabel = challenge.RegionKey
	}
	var issued model.IssuedLogin
	var newSessionID string
	var revoked int64
	err = s.tx.WithinTx(ctx, func(ctx context.Context) error {
		consumed, err := s.users.ConsumeEmailCodeByID(ctx, user.ID, row.ID, model.EmailCodePurposeLoginRegion, now)
		if err != nil {
			return err
		}
		if !consumed {
			return regionChallengeInvalid("验证码已使用，请重新登录")
		}
		if err := s.users.ResetUserRegion(ctx, user.ID, now); err != nil {
			return err
		}
		// 查不到归属地的 unknown 绝不写成可信地区；但仍然放行本次登录。
		if challenge.RegionKey != "" && challenge.RegionKey != geoip.UnknownKey {
			if err := s.users.SetUserTrustedRegion(ctx, user.ID, challenge.RegionKey, toLabel, now); err != nil {
				return err
			}
			user.TrustedRegion = challenge.RegionKey
			user.TrustedRegionLabel = toLabel
		}
		// 其他设备全部下线：新登录还没落库，此时吊销全部现存会话即可。
		revoked, err = s.sessions.RevokeLoginSessionsOf(ctx, user.ID, "", model.SessionRevokeRegionChanged, now)
		if err != nil {
			return err
		}
		// 邮箱刚刚验证过：新登录会话顺带获得票 26 的高危操作解锁态，
		// 不再重复要一次验证码。票 26 关闭时无需设置。
		var stepUpUntil *time.Time
		if s.StepUpEnabled() {
			until := now.Add(s.stepUp.UnlockTTL)
			stepUpUntil = &until
		}
		issued, newSessionID, err = s.issueLoginWithSessionInTx(ctx, user, stepUpUntil)
		if err != nil {
			return err
		}
		return s.audit.Record(ctx, s.newAuditEntry(ctx, user.ID, model.AuditAuthRegionVerified, user.ID,
			map[string]any{
				"from_region":   fromLabel,
				"to_region":     toLabel,
				"region_key":    challenge.RegionKey,
				"revoked":       revoked,
				"session_id":    newSessionID,
				"step_up_grant": stepUpUntil != nil,
			}))
	})
	if err != nil {
		var serviceErr *services.Error
		if errors.As(err, &serviceErr) {
			return model.IssuedLogin{}, serviceErr
		}
		return model.IssuedLogin{}, fmt.Errorf("failed to verify login region: %w", err)
	}
	s.markRegionChallengeUsed(challenge.ID, challenge.ExpiresAt)
	s.sendRegionChanged(ctx, user.Email, fromLabel, toLabel, now)
	return issued, nil
}

// ResendRegionCode 重发异地登录验证码：60 秒冷却，锁定中返回 429。
func (s *Service) ResendRegionCode(ctx context.Context, challengeToken string) error {
	if !s.RegionGuardEnabled() {
		return regionDisabledError()
	}
	if ok, after := s.regionIP.Allow("region:request:ip:" + contextx.IP(ctx)); !ok {
		return services.RateLimited(after)
	}
	challenge, err := s.parseRegionChallenge(ctx, challengeToken)
	if err != nil {
		return err
	}
	user, err := s.users.GetUserByID(ctx, challenge.UserID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return authRejected()
		}
		return fmt.Errorf("failed to load user: %w", err)
	}
	if user.Status != model.UserStatusActive {
		return services.NewError(401, model.CodeAccountDisabled, "账号已被停用")
	}
	now := s.nowAt()
	if err := s.clearExpiredRegionLock(ctx, user, now); err != nil {
		return err
	}
	if user.RegionLockedUntil != nil && user.RegionLockedUntil.After(now) {
		return regionLockedError(user.RegionLockedUntil.Sub(now))
	}
	if latest, err := s.users.LatestEmailCodeByUser(ctx, user.ID, model.EmailCodePurposeLoginRegion); err == nil {
		if elapsed := now.Sub(latest.CreatedAt); elapsed < s.region.ResendCooldown {
			return services.RateLimited(s.region.ResendCooldown - elapsed)
		}
	} else if !errors.Is(err, model.ErrNotFound) {
		return fmt.Errorf("failed to load login region code: %w", err)
	}
	region := geoip.Region{Key: challenge.RegionKey, Label: challenge.RegionLabel}
	if err := s.issueRegionCode(ctx, user, region, now, true); err != nil {
		return err
	}
	return nil
}

// registerRegionFailure 记一次错码：验证码尝试数与账号累计失败数各加一，
// 达到上限时烧毁验证码、锁定登录并发告警邮件。
func (s *Service) registerRegionFailure(ctx context.Context, user *model.User, challenge regionChallengePayload, row *model.EmailCode, now time.Time) error {
	var failCount int
	locked := false
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		attempts, err := s.users.BumpEmailCodeAttempts(ctx, user.ID, row.ID, model.EmailCodePurposeLoginRegion)
		if err != nil {
			return err
		}
		failCount, err = s.users.IncrementUserRegionFailCount(ctx, user.ID)
		if err != nil {
			return err
		}
		if err := s.audit.Record(ctx, s.newAuditEntry(ctx, user.ID, model.AuditAuthRegionVerifyFailed, user.ID,
			map[string]any{
				"attempts":   attempts,
				"fail_count": failCount,
				"to_region":  challenge.RegionLabel,
				"region_key": challenge.RegionKey,
				"code_id":    row.ID,
			})); err != nil {
			return err
		}
		if attempts >= s.region.MaxAttempts {
			// 单个验证码的错误次数用完：烧毁它，必须重新发码。
			if _, err := s.users.ConsumeEmailCodeByID(ctx, user.ID, row.ID, model.EmailCodePurposeLoginRegion, now); err != nil {
				return err
			}
		}
		if failCount >= s.region.MaxAttempts {
			locked = true
			if err := s.users.LockUserRegion(ctx, user.ID, now.Add(s.region.LockDuration), now); err != nil {
				return err
			}
			if err := s.audit.Record(ctx, s.newAuditEntry(ctx, user.ID, model.AuditAuthRegionLocked, user.ID,
				map[string]any{"fail_count": failCount, "to_region": challenge.RegionLabel})); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to register login region failure: %w", err)
	}
	if locked {
		s.sendRegionLocked(ctx, user.Email, regionFromLabel(user), challenge.RegionLabel, now)
		return regionLockedError(s.region.LockDuration)
	}
	remaining := s.region.MaxAttempts - failCount
	if remaining < 0 {
		remaining = 0
	}
	return regionChallengeInvalid(fmt.Sprintf("验证码不正确，还可尝试 %d 次", remaining))
}

// clearExpiredRegionLock 在锁定到期后惰性清零失败计数与锁定时间。调用方
// 已持有用户快照，这里同步更新快照，避免后续判断继续看到旧值。
func (s *Service) clearExpiredRegionLock(ctx context.Context, user *model.User, now time.Time) error {
	if user.RegionLockedUntil == nil || user.RegionLockedUntil.After(now) {
		return nil
	}
	if err := s.users.ResetUserRegion(ctx, user.ID, now); err != nil {
		return err
	}
	user.RegionLockedUntil = nil
	user.RegionFailCount = 0
	return nil
}

// regionFromLabel 返回账号当前可信地区给人看的名字；没有时返回空串，
// 前端据此显示“首次在该地区登录”。
func regionFromLabel(user *model.User) string {
	if user.TrustedRegionLabel != "" {
		return user.TrustedRegionLabel
	}
	return user.TrustedRegion
}

// regionVerificationRequired 构造 403 region_verification_required。
func regionVerificationRequired(challengeToken, fromRegion, toRegion string, cooldown time.Duration) *services.Error {
	return &services.Error{
		Status:  403,
		Code:    model.CodeRegionVerificationRequired,
		Message: "检测到异地登录，请用邮箱验证码确认",
		Meta: map[string]any{
			"challenge_token":  challengeToken,
			"from_region":      fromRegion,
			"to_region":        toRegion,
			"cooldown_seconds": int64(cooldown / time.Second),
			"expires_in":       int64(RegionChallengeTTL / time.Second),
		},
	}
}

// regionLockedError 构造 429 region_locked；接口层按 RetryAfter 写
// meta.retry_after 秒数。
func regionLockedError(retryAfter time.Duration) *services.Error {
	return &services.Error{
		Status:     429,
		Code:       model.CodeRegionLocked,
		Message:    "异地登录验证已暂时锁定，请稍后再试",
		RetryAfter: retryAfter,
	}
}

// regionDisabledError 在配置关闭时给调用方一个明确的参数错误。
func regionDisabledError() *services.Error {
	return services.NewError(400, model.CodeValidationFailed, "异地登录验证未启用")
}
