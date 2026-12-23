// 高危操作邮箱二次验证的发码与校验（票 26）。验证码写入 email_codes，
// purpose=step_up 且绑定当前登录会话；锁定计数落在 users 表。
package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/services"
)

// RequestStepUpCode 生成 6 位一次性验证码并发到用户邮箱。
// 锁定中返回 429 step_up_locked；同一会话 60 秒内重复发码返回 429
// rate_limited。新码落库前把本会话上一条未用的验证码作废。
func (s *Service) RequestStepUpCode(ctx context.Context, userID, sessionID string) error {
	if !s.stepUp.Enabled {
		return stepUpDisabledError()
	}
	if ok, after := s.stepUpIP.Allow("stepup:request:ip:" + contextx.IP(ctx)); !ok {
		return services.RateLimited(after)
	}
	user, err := s.users.GetUserByID(ctx, userID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return authRejected()
		}
		return fmt.Errorf("failed to load user: %w", err)
	}
	now := s.nowAt()
	if err := s.clearExpiredLock(ctx, user, now); err != nil {
		return err
	}
	if user.StepUpLockedUntil != nil && user.StepUpLockedUntil.After(now) {
		return stepUpLockedError(user.StepUpLockedUntil.Sub(now))
	}
	// 失败窗口滑走：连续失败只统计最近 10 分钟内的尝试。找不到旧码或旧码
	// 已超出窗口时把账号计数清零。
	if user.StepUpFailCount > 0 {
		latest, err := s.users.LatestEmailCodeByUser(ctx, userID, model.EmailCodePurposeStepUp)
		if err != nil && !errors.Is(err, model.ErrNotFound) {
			return err
		}
		if latest == nil || now.Sub(latest.CreatedAt) >= StepUpFailWindow {
			if err := s.users.ResetUserStepUp(ctx, userID, now); err != nil {
				return err
			}
		}
	}
	if latest, err := s.users.LatestStepUpCodeOfSession(ctx, userID, sessionID, model.EmailCodePurposeStepUp); err == nil {
		if elapsed := now.Sub(latest.CreatedAt); elapsed < s.stepUp.ResendCooldown {
			return services.RateLimited(s.stepUp.ResendCooldown - elapsed)
		}
	} else if !errors.Is(err, model.ErrNotFound) {
		return err
	}
	code, err := crypto.NewNumericCode(StepUpCodeDigits)
	if err != nil {
		return services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
	codeHash, err := s.hasher.Hash(code)
	if err != nil {
		s.log.Error("failed to hash step-up code", "err", err)
		return services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
	err = s.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.users.ConsumeEmailCodesOfSession(ctx, userID, sessionID, model.EmailCodePurposeStepUp, now); err != nil {
			return err
		}
		if err := s.users.CreateEmailCode(ctx, &model.EmailCode{
			ID:             newID(),
			UserID:         userID,
			CodeHash:       codeHash,
			Purpose:        model.EmailCodePurposeStepUp,
			LoginSessionID: sessionID,
			ExpiresAt:      now.Add(s.stepUp.CodeTTL),
			CreatedAt:      now,
		}); err != nil {
			return err
		}
		return s.audit.Record(ctx, s.newAuditEntry(ctx, userID, model.AuditAuthStepUpRequested, userID,
			map[string]any{"session_id": sessionID}))
	})
	if err != nil {
		return fmt.Errorf("failed to request step-up code: %w", err)
	}
	s.sendStepUpCode(ctx, user.Email, code, now)
	return nil
}

// VerifyStepUpCode 校验验证码。错码累计失败次数，达到上限时烧毁验证码、
// 锁定账号高危功能并发安全告警邮件；正确时消费验证码、清零计数、给当前
// 登录会话置解锁到期时间。rememberDays 是「N 天内不再要求」的勾选档位
// （票 78）：1–7 写 now+N*24h（只对本次登录会话有效，重新登录/换设备/
// 主动上锁后仍要重验），0/缺省维持现状 30 分钟滑动窗，越界由
// normalizeRememberDays 收敛（>7 归 7、负数按 0）。
func (s *Service) VerifyStepUpCode(ctx context.Context, userID, sessionID, code string, rememberDays int) (StepUpStatus, error) {
	if !s.stepUp.Enabled {
		return StepUpStatus{}, stepUpDisabledError()
	}
	if ok, after := s.stepUpVIP.Allow("stepup:verify:ip:" + contextx.IP(ctx)); !ok {
		return StepUpStatus{}, services.RateLimited(after)
	}
	if code == "" {
		return StepUpStatus{}, services.ValidationError([]model.FieldIssue{{Field: "code", Rule: "required"}})
	}
	user, err := s.users.GetUserByID(ctx, userID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return StepUpStatus{}, authRejected()
		}
		return StepUpStatus{}, fmt.Errorf("failed to load user: %w", err)
	}
	now := s.nowAt()
	if err := s.clearExpiredLock(ctx, user, now); err != nil {
		return StepUpStatus{}, err
	}
	if user.StepUpLockedUntil != nil && user.StepUpLockedUntil.After(now) {
		return StepUpStatus{}, stepUpLockedError(user.StepUpLockedUntil.Sub(now))
	}
	row, err := s.users.LatestStepUpCodeOfSession(ctx, userID, sessionID, model.EmailCodePurposeStepUp)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return StepUpStatus{}, stepUpCodeInvalid("验证码不正确或已过期，请重新获取")
		}
		return StepUpStatus{}, fmt.Errorf("failed to load step-up code: %w", err)
	}
	if row.ConsumedAt != nil || now.After(row.ExpiresAt) || row.Attempts >= s.stepUp.MaxAttempts {
		return StepUpStatus{}, stepUpCodeInvalid("验证码已使用或已过期，请重新获取")
	}
	matched, err := s.hasher.Verify(code, row.CodeHash)
	if err != nil {
		s.log.Error("failed to verify step-up code hash", "err", err)
		return StepUpStatus{}, services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
	if !matched {
		return StepUpStatus{}, s.registerStepUpFailure(ctx, user, row, now)
	}
	// 归一化后的记住档位（票 78）：审计里记它与生成的 until，和
	// registerStepUpFailure 记 attempts 的先例一致。
	days := normalizeRememberDays(rememberDays)
	var until time.Time
	err = s.tx.WithinTx(ctx, func(ctx context.Context) error {
		consumed, err := s.users.ConsumeEmailCodeByID(ctx, userID, row.ID, model.EmailCodePurposeStepUp, now)
		if err != nil {
			return err
		}
		if !consumed {
			return stepUpCodeInvalid("验证码已使用，请重新获取")
		}
		if err := s.users.ResetUserStepUp(ctx, userID, now); err != nil {
			return err
		}
		// 解锁到期时间（票 78）：勾选记住 N 天时写更远的 now+N*24h，否则
		// 现状 now+ttl。验证是显式重验，直接写新值（与守卫的只延长不同：
		// 主动上锁清空后，用户重新勾选的档位照常生效）。
		until = now.Add(s.stepUp.UnlockTTL)
		if days > 0 {
			until = now.Add(time.Duration(days) * 24 * time.Hour)
		}
		if err := s.users.SetLoginSessionStepUpVerifiedUntil(ctx, userID, sessionID, until); err != nil {
			return err
		}
		return s.audit.Record(ctx, s.newAuditEntry(ctx, userID, model.AuditAuthStepUpVerified, userID,
			map[string]any{
				"session_id":    sessionID,
				"remember_days": days,
				"until":         until.UTC().Format(time.RFC3339),
			}))
	})
	if err != nil {
		var serviceErr *services.Error
		if errors.As(err, &serviceErr) {
			return StepUpStatus{}, serviceErr
		}
		return StepUpStatus{}, fmt.Errorf("failed to verify step-up code: %w", err)
	}
	return StepUpStatus{Required: true, Unlocked: true, ExpiresAt: &until}, nil
}

// RelockStepUp 主动上锁：清空当前登录的解锁态，下一次高危操作立即重新
// 要求邮箱验证。
func (s *Service) RelockStepUp(ctx context.Context, userID, sessionID string) error {
	if !s.stepUp.Enabled {
		return nil
	}
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.users.ClearLoginSessionStepUpVerifiedUntil(ctx, userID, sessionID); err != nil {
			return err
		}
		return s.audit.Record(ctx, s.newAuditEntry(ctx, userID, model.AuditAuthStepUpRelocked, userID,
			map[string]any{"session_id": sessionID}))
	})
	if err != nil {
		return fmt.Errorf("failed to relock step-up: %w", err)
	}
	return nil
}

// registerStepUpFailure 记一次错码：验证码尝试数与账号累计失败数各加一，
// 达到上限时烧毁验证码、锁定账号并发告警邮件。
func (s *Service) registerStepUpFailure(ctx context.Context, user *model.User, row *model.EmailCode, now time.Time) error {
	var failCount int
	locked := false
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		attempts, err := s.users.BumpEmailCodeAttempts(ctx, user.ID, row.ID, model.EmailCodePurposeStepUp)
		if err != nil {
			return err
		}
		failCount, err = s.users.IncrementUserStepUpFailCount(ctx, user.ID)
		if err != nil {
			return err
		}
		if err := s.audit.Record(ctx, s.newAuditEntry(ctx, user.ID, model.AuditAuthStepUpFailed, user.ID,
			map[string]any{"session_id": row.LoginSessionID, "attempts": attempts, "fail_count": failCount})); err != nil {
			return err
		}
		if attempts >= s.stepUp.MaxAttempts {
			// 单个验证码的错误次数用完：烧毁它，必须重新发码。
			if _, err := s.users.ConsumeEmailCodeByID(ctx, user.ID, row.ID, model.EmailCodePurposeStepUp, now); err != nil {
				return err
			}
		}
		if failCount >= s.stepUp.MaxAttempts {
			locked = true
			if err := s.users.LockUserStepUp(ctx, user.ID, now.Add(s.stepUp.LockDuration), now); err != nil {
				return err
			}
			if err := s.audit.Record(ctx, s.newAuditEntry(ctx, user.ID, model.AuditAuthStepUpLocked, user.ID,
				map[string]any{"session_id": row.LoginSessionID, "fail_count": failCount})); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to register step-up failure: %w", err)
	}
	if locked {
		s.sendStepUpLocked(ctx, user.Email, now)
		return stepUpLockedError(s.stepUp.LockDuration)
	}
	remaining := s.stepUp.MaxAttempts - failCount
	if remaining < 0 {
		remaining = 0
	}
	return stepUpCodeInvalid(fmt.Sprintf("验证码不正确，还可尝试 %d 次", remaining))
}

// clearExpiredLock 在锁定到期后惰性清零失败计数与锁定时间。调用方已持有
// 用户快照，这里同步更新快照，避免后续判断继续看到旧值。
func (s *Service) clearExpiredLock(ctx context.Context, user *model.User, now time.Time) error {
	if user.StepUpLockedUntil == nil || user.StepUpLockedUntil.After(now) {
		return nil
	}
	if err := s.users.ResetUserStepUp(ctx, user.ID, now); err != nil {
		return err
	}
	user.StepUpLockedUntil = nil
	user.StepUpFailCount = 0
	return nil
}
