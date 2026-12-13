// Package migrations 的版本 14 模型快照：只列该版本涉及的表。
// AutoMigrate 只加列不删列：users 在版本 13（step_up_fail_count /
// step_up_locked_until）的基础上补异地登录地区守卫的四个列（票 25）：
// trusted_region、trusted_region_label、region_fail_count 与
// region_locked_until。
package migrations

import "time"

// s14User 是版本 14 时点的 users 快照：版本 1 的全部列 + 版本 13 的二次
// 验证锁定列 + 版本 14 的可信地区与地区验证锁定列。
type s14User struct {
	ID              string     `gorm:"column:id;size:36;primaryKey"`
	Email           string     `gorm:"column:email;size:255;uniqueIndex;not null"`
	PasswordHash    string     `gorm:"column:password_hash;size:255;not null"`
	Role            string     `gorm:"column:role;size:16;not null;default:user"`
	Status          string     `gorm:"column:status;size:16;not null;default:pending"`
	EmailVerifiedAt *time.Time `gorm:"column:email_verified_at"`
	QuotaMaxTokens  *int       `gorm:"column:quota_max_tokens"`
	QuotaMaxHolds   *int       `gorm:"column:quota_max_holds"`
	// 票 26：高危操作二次验证的账号级锁定状态。
	StepUpFailCount   int        `gorm:"column:step_up_fail_count;not null;default:0"`
	StepUpLockedUntil *time.Time `gorm:"column:step_up_locked_until"`
	// 票 25：单一可信地区与地区验证失败锁定状态。
	TrustedRegion      string     `gorm:"column:trusted_region;size:128;not null;default:''"`
	TrustedRegionLabel string     `gorm:"column:trusted_region_label;size:128;not null;default:''"`
	RegionFailCount    int        `gorm:"column:region_fail_count;not null;default:0"`
	RegionLockedUntil  *time.Time `gorm:"column:region_locked_until"`
	CreatedAt          time.Time  `gorm:"column:created_at;not null"`
	UpdatedAt          time.Time  `gorm:"column:updated_at;not null"`
}

func (s14User) TableName() string { return "users" }
