package model

import "time"

// PasswordReset 是找回密码令牌（system-design 1.1 password_resets）。
// 令牌明文只出现在重置链接里，库里只存 SHA-256 散列；30 分钟有效、一次性。
type PasswordReset struct {
	ID         string     `gorm:"column:id;primaryKey;size:36"`
	UserID     string     `gorm:"column:user_id;size:36;not null"`
	TokenHash  string     `gorm:"column:token_hash;size:64;not null"`
	ExpiresAt  time.Time  `gorm:"column:expires_at;not null"`
	ConsumedAt *time.Time `gorm:"column:consumed_at"`
	CreatedAt  time.Time  `gorm:"column:created_at;not null"`
	CreatedIP  string     `gorm:"column:created_ip;size:64;not null;default:''"`
}
