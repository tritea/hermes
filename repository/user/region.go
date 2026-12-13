// 异地登录地区守卫（票 25）的账号级状态：单一可信地区、地区验证失败
// 计数与锁定到期时间。状态落在 users 表，服务重启不会清零。
package user

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// SetUserTrustedRegion 直接替换账号的可信地区与展示地名（票 25：验证通过
// 后换成新城市，不做合并）。调用方负责不写入 unknown。
func (s *Store) SetUserTrustedRegion(ctx context.Context, userID, region, label string, now time.Time) error {
	result := dbtx.From(ctx, s.db).Model(&model.User{}).
		Where("id = ?", userID).
		Updates(map[string]any{
			"trusted_region":       region,
			"trusted_region_label": label,
			"updated_at":           now,
		})
	if result.Error != nil {
		return fmt.Errorf("failed to set trusted region: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("用户 %s 不存在: %w", userID, model.ErrNotFound)
	}
	return nil
}

// IncrementUserRegionFailCount 把账号的地区验证失败计数加一，返回加一后的
// 值。先更新再回读，计数是咨询性数字，两步之间没有原子性要求。
func (s *Store) IncrementUserRegionFailCount(ctx context.Context, userID string) (int, error) {
	handle := dbtx.From(ctx, s.db)
	if err := handle.Model(&model.User{}).
		Where("id = ?", userID).
		Update("region_fail_count", gorm.Expr("region_fail_count + 1")).Error; err != nil {
		return 0, fmt.Errorf("failed to bump region fail count: %w", err)
	}
	var user model.User
	if err := handle.Select("region_fail_count").
		Where("id = ?", userID).
		First(&user).Error; err != nil {
		return 0, fmt.Errorf("failed to reload region fail count: %w", err)
	}
	return user.RegionFailCount, nil
}

// ResetUserRegion 清零地区验证失败计数并解除锁定。验证通过或锁定到期后
// 再次使用时调用。
func (s *Store) ResetUserRegion(ctx context.Context, userID string, now time.Time) error {
	if err := dbtx.From(ctx, s.db).Model(&model.User{}).
		Where("id = ?", userID).
		Updates(map[string]any{
			"region_fail_count":   0,
			"region_locked_until": nil,
			"updated_at":          now,
		}).Error; err != nil {
		return fmt.Errorf("failed to reset region state: %w", err)
	}
	return nil
}

// LockUserRegion 把账号的登录锁定到 until，并保留当前失败计数。
func (s *Store) LockUserRegion(ctx context.Context, userID string, until, now time.Time) error {
	if err := dbtx.From(ctx, s.db).Model(&model.User{}).
		Where("id = ?", userID).
		Updates(map[string]any{
			"region_locked_until": until,
			"updated_at":          now,
		}).Error; err != nil {
		return fmt.Errorf("failed to lock region guard: %w", err)
	}
	return nil
}
