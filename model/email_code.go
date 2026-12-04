package model

import "time"

// EmailCode 是邮箱验证码（system-design 1.1 email_codes）。
// 只存 Argon2id 散列，明文只出现在邮件里；一次性，限制尝试次数。
type EmailCode struct {
	ID         string     `gorm:"column:id;primaryKey;size:36"`
	UserID     string     `gorm:"column:user_id;size:36;not null"`
	CodeHash   string     `gorm:"column:code_hash;size:255;not null"`
	Attempts   int        `gorm:"column:attempts;not null"`
	ExpiresAt  time.Time  `gorm:"column:expires_at;not null"`
	ConsumedAt *time.Time `gorm:"column:consumed_at"`
	CreatedAt  time.Time  `gorm:"column:created_at;not null"`
}
