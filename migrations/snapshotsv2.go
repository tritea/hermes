// Package migrations 的版本 2 模型快照：只列该版本涉及的表。
// AutoMigrate 只加列不删列，给 password_resets 补上 created_ip。
package migrations

import "time"

// s2PasswordReset 是版本 2 时点的 password_resets 快照：
// 在版本 1 的基础上补 created_ip（system-design 1.1）。
type s2PasswordReset struct {
	ID         string     `gorm:"column:id;size:36;primaryKey"`
	UserID     string     `gorm:"column:user_id;size:36;index;not null"`
	TokenHash  string     `gorm:"column:token_hash;size:64;uniqueIndex;not null"`
	ExpiresAt  time.Time  `gorm:"column:expires_at;not null"`
	ConsumedAt *time.Time `gorm:"column:consumed_at"`
	CreatedAt  time.Time  `gorm:"column:created_at;not null"`
	CreatedIP  string     `gorm:"column:created_ip;size:64;not null;default:''"`
}

func (s2PasswordReset) TableName() string { return "password_resets" }
