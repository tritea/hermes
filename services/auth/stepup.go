// 高危操作邮箱二次验证（票 26，security-design §5 C2）：远程操作、权限
// 批准（allow/answer）、创建接入码、修改密码等高危动作，要求当前登录会话
// 先通过一次邮箱验证码解锁。即使账号密码全部泄露，攻击者也拿不到邮箱里的
// 验证码；连续输错达到上限直接锁定账号的高危功能一段时间。
//
// 安全边界：
//   - 验证码只存 Argon2id 散列（复用注册流程的散列器与 email_codes 表），
//     写码时固定 purpose=step_up 并绑定当前登录会话；
//   - 解锁态落在 login_sessions.step_up_verified_until，换设备/新登录/
//     登出/到期/主动上锁立即失效；refresh 轮换原样带过去；
//   - 失败计数与锁定到期时间落在 users 表，服务重启不会清零。
//
// 本文件放配置归一化、状态查询与统一守卫；发码/校验在 stepup_code.go，
// 邮件在 stepup_mail.go。
package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// 二次验证的默认值与限流阈值。配置未给值时用这些安全默认值。
const (
	StepUpCodeDigits = 6

	defaultStepUpUnlockTTL      = 30 * time.Minute
	defaultStepUpCodeTTL        = 10 * time.Minute
	defaultStepUpResendCooldown = 60 * time.Second
	defaultStepUpMaxAttempts    = 5
	defaultStepUpLockDuration   = 30 * time.Minute
	// StepUpFailWindow 是“连续失败”的滚动窗口：验证码本身 10 分钟有效，
	// 超过这个窗口的旧失败不再累计。
	StepUpFailWindow = 10 * time.Minute
	// StepUpMaxRememberDays 是「N 天内不再要求」的档位上限（票 78 用户拍板
	// 封顶 7 天）：verify 请求的记住天数超过它一律收敛为它，负数按缺省。
	StepUpMaxRememberDays = 7
	// 每地址上限，与现有认证端点同一量级。
	StepUpRequestsPerIPPerHour = 10
	StepUpVerifiesPerIPPerHour = 30
)

// StepUpStatus 是前端状态区与守卫共用的视图。
type StepUpStatus struct {
	Required    bool
	Unlocked    bool
	ExpiresAt   *time.Time
	LockedUntil *time.Time
	RetryAfter  int64 // 锁定时还需等待的秒数；未锁定为 0
}

// normalizeStepUpConfig 给零值 TTL 与次数兜底：配置解析与测试装配都可能
// 只给 Enabled，不能把零值当成“立即过期”。
func normalizeStepUpConfig(cfg StepUpConfig) StepUpConfig {
	if cfg.UnlockTTL <= 0 {
		cfg.UnlockTTL = defaultStepUpUnlockTTL
	}
	if cfg.CodeTTL <= 0 {
		cfg.CodeTTL = defaultStepUpCodeTTL
	}
	if cfg.ResendCooldown <= 0 {
		cfg.ResendCooldown = defaultStepUpResendCooldown
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = defaultStepUpMaxAttempts
	}
	if cfg.LockDuration <= 0 {
		cfg.LockDuration = defaultStepUpLockDuration
	}
	return cfg
}

// normalizeRememberDays 收敛 verify 请求的 remember_days（票 78）：勾选
// 「N 天内不再要求」时本次登录会话的解锁到期写 now+N*24h。0（缺省）维持
// 现状 30 分钟滑动窗；负数按 0；超过 StepUpMaxRememberDays 收敛为上限
// （用户拍板封顶 7 天，不提供更长档位）。
func normalizeRememberDays(days int) int {
	switch {
	case days < 0:
		return 0
	case days > StepUpMaxRememberDays:
		return StepUpMaxRememberDays
	default:
		return days
	}
}

// StepUpEnabled 报告守卫是否生效。
func (s *Service) StepUpEnabled() bool { return s.stepUp.Enabled }

// StepUpStatus 返回当前登录会话的解锁状态。锁定到期后在这里惰性清理
// 账号的失败计数与锁定时间。
func (s *Service) StepUpStatus(ctx context.Context, userID, sessionID string) (StepUpStatus, error) {
	if !s.stepUp.Enabled {
		return StepUpStatus{}, nil
	}
	user, err := s.users.GetUserByID(ctx, userID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return StepUpStatus{}, authRejected()
		}
		return StepUpStatus{}, fmt.Errorf("failed to load user: %w", err)
	}
	now := s.nowAt()
	status := StepUpStatus{Required: true}
	if user.StepUpLockedUntil != nil {
		if user.StepUpLockedUntil.After(now) {
			status.LockedUntil = user.StepUpLockedUntil
			status.RetryAfter = secondsUntil(*user.StepUpLockedUntil, now)
		} else if err := s.users.ResetUserStepUp(ctx, userID, now); err != nil {
			return StepUpStatus{}, err
		}
	}
	session, err := s.sessions.GetLoginSessionByID(ctx, userID, sessionID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return StepUpStatus{}, authRejected()
		}
		return StepUpStatus{}, fmt.Errorf("failed to load login session: %w", err)
	}
	// 账号级锁定优先于会话级解锁：锁定期间即使此前已解锁，高危操作也会
	// 被 429 拦下，状态视图不应显示“已通过”。
	if status.RetryAfter == 0 && session.StepUpVerifiedUntil != nil && session.StepUpVerifiedUntil.After(now) {
		status.Unlocked = true
		status.ExpiresAt = session.StepUpVerifiedUntil
	}
	return status, nil
}

// RequireStepUp 是统一守卫：账号锁定时 429 step_up_locked（带 retry_after），
// 当前登录未解锁或已过期时 403 step_up_required。通过时把解锁到期时间滑动
// 续到 now+unlock_ttl——用户连续操作时不会中途重新验证；续期只延长不缩短
// （票 78），勾选记住 N 天后第一次通过守卫不会把更远的到期缩回 30 分钟。
func (s *Service) RequireStepUp(ctx context.Context, userID, sessionID string) error {
	if !s.stepUp.Enabled {
		return nil
	}
	user, err := s.users.GetUserByID(ctx, userID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return authRejected()
		}
		return fmt.Errorf("failed to load user: %w", err)
	}
	now := s.nowAt()
	if user.StepUpLockedUntil != nil {
		if user.StepUpLockedUntil.After(now) {
			return stepUpLockedError(user.StepUpLockedUntil.Sub(now))
		}
		// 锁定到期：清掉失败计数，下一次操作重新从头计算。
		if err := s.users.ResetUserStepUp(ctx, userID, now); err != nil {
			return err
		}
	}
	session, err := s.sessions.GetLoginSessionByID(ctx, userID, sessionID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return authRejected()
		}
		return fmt.Errorf("failed to load login session: %w", err)
	}
	if session.StepUpVerifiedUntil == nil || !session.StepUpVerifiedUntil.After(now) {
		return services.NewError(403, model.CodeStepUpRequired, "请先完成邮箱安全验证")
	}
	// 滑动续期只延长不缩短（票 78；审查修复改走 CAS 写）：现值更早才写
	// now+ttl——记住 N 天时现值更晚，写不进去不缩水；lock 已清空（NULL
	// 不满足比较条件）也写不进去，守卫带旧读值的迟到延长不会撤销主动上锁。
	// 没有匹配行是正常结果（无需延长或已上锁），不是错误。
	if err := s.users.ExtendLoginSessionStepUpVerifiedUntil(ctx, userID, sessionID, now.Add(s.stepUp.UnlockTTL)); err != nil {
		return err
	}
	return nil
}

// stepUpLockedError 构造 429 step_up_locked；接口层按 RetryAfter 写
// meta.retry_after 秒数。
func stepUpLockedError(retryAfter time.Duration) *services.Error {
	return &services.Error{
		Status:     429,
		Code:       model.CodeStepUpLocked,
		Message:    "邮箱安全验证已暂时锁定，请稍后再试",
		RetryAfter: retryAfter,
	}
}

// stepUpCodeInvalid 是验证码相关的参数错误。
func stepUpCodeInvalid(message string) *services.Error {
	return services.NewError(400, model.CodeValidationFailed, message)
}

// stepUpDisabledError 在配置关闭时给调用方一个明确的参数错误；前端不会
// 在这个状态下发起验证（status.required=false）。
func stepUpDisabledError() *services.Error {
	return services.NewError(400, model.CodeValidationFailed, "邮箱安全验证未启用")
}

// secondsUntil 把到期时间折算成向上取整的剩余秒数。
func secondsUntil(until, now time.Time) int64 {
	if !until.After(now) {
		return 0
	}
	return int64((until.Sub(now) + time.Second - 1) / time.Second)
}
