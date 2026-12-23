// 高危操作邮箱二次验证（票 26）的账号级与登录级状态。
// 失败计数与锁定到期时间落在 users 表，解锁到期时间落在 login_sessions 表：
// 状态必须跨服务重启存活，不能只放在内存里。
package user

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// IncrementUserStepUpFailCount 把账号的二次验证失败计数加一，返回加一后的
// 值。先更新再回读，计数是咨询性数字，两步之间没有原子性要求。
func (s *Store) IncrementUserStepUpFailCount(ctx context.Context, userID string) (int, error) {
	handle := dbtx.From(ctx, s.db)
	if err := handle.Model(&model.User{}).
		Where("id = ?", userID).
		Update("step_up_fail_count", gorm.Expr("step_up_fail_count + 1")).Error; err != nil {
		return 0, fmt.Errorf("failed to bump step-up fail count: %w", err)
	}
	var user model.User
	if err := handle.Select("step_up_fail_count").
		Where("id = ?", userID).
		First(&user).Error; err != nil {
		return 0, fmt.Errorf("failed to reload step-up fail count: %w", err)
	}
	return user.StepUpFailCount, nil
}

// ResetUserStepUp 清零失败计数并解除锁定。验证通过、锁定到期后再次使用
// 或新一轮失败窗口开始时调用。
func (s *Store) ResetUserStepUp(ctx context.Context, userID string, now time.Time) error {
	if err := dbtx.From(ctx, s.db).Model(&model.User{}).
		Where("id = ?", userID).
		Updates(map[string]any{
			"step_up_fail_count":   0,
			"step_up_locked_until": nil,
			"updated_at":           now,
		}).Error; err != nil {
		return fmt.Errorf("failed to reset step-up state: %w", err)
	}
	return nil
}

// LockUserStepUp 把账号的高危操作锁定到 until，并保留当前失败计数。
func (s *Store) LockUserStepUp(ctx context.Context, userID string, until, now time.Time) error {
	if err := dbtx.From(ctx, s.db).Model(&model.User{}).
		Where("id = ?", userID).
		Updates(map[string]any{
			"step_up_locked_until": until,
			"updated_at":           now,
		}).Error; err != nil {
		return fmt.Errorf("failed to lock step-up: %w", err)
	}
	return nil
}

// SetLoginSessionStepUpVerifiedUntil 设置一条登录的解锁到期时间。属主
// 条件内建：目标必须是当前用户自己的登录行。
func (s *Store) SetLoginSessionStepUpVerifiedUntil(ctx context.Context, userID, sessionID string, until time.Time) error {
	result := dbtx.From(ctx, s.db).Model(&model.LoginSession{}).
		Where("id = ? AND user_id = ?", sessionID, userID).
		Update("step_up_verified_until", until)
	if result.Error != nil {
		return fmt.Errorf("failed to set step-up verified until: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("登录记录 %s 不存在: %w", sessionID, model.ErrNotFound)
	}
	return nil
}

// ExtendLoginSessionStepUpVerifiedUntil 只延长登录的解锁到期时间（票 78
// 审查修复）：CAS 写入——现值严格小于目标才 UPDATE。NULL 不满足比较条件
// （SQL 里 NULL < ? 结果为 NULL，不匹配），所以 lock 清空后守卫带旧读值的
// 迟到延长写不进去，主动上锁不会被静默撤销。没有匹配行（无需延长或已
// 上锁）视为成功无事发生，不算 not-found。SQLite 与 PostgreSQL 对 NULL
// 参与比较的语义一致，双方言都吃这条参数化 WHERE。
func (s *Store) ExtendLoginSessionStepUpVerifiedUntil(ctx context.Context, userID, sessionID string, until time.Time) error {
	result := dbtx.From(ctx, s.db).Model(&model.LoginSession{}).
		Where("id = ? AND user_id = ? AND step_up_verified_until < ?", sessionID, userID, until).
		Update("step_up_verified_until", until)
	if result.Error != nil {
		return fmt.Errorf("failed to extend step-up verified until: %w", result.Error)
	}
	return nil
}

// ClearLoginSessionStepUpVerifiedUntil 主动上锁：清空当前登录的解锁态。
func (s *Store) ClearLoginSessionStepUpVerifiedUntil(ctx context.Context, userID, sessionID string) error {
	if err := dbtx.From(ctx, s.db).Model(&model.LoginSession{}).
		Where("id = ? AND user_id = ?", sessionID, userID).
		Update("step_up_verified_until", nil).Error; err != nil {
		return fmt.Errorf("failed to clear step-up verified until: %w", err)
	}
	return nil
}
