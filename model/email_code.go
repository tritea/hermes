package model

import "time"

// 验证码用途的封闭词汇（票 26）：注册激活与高危操作二次验证共用
// email_codes 表，查询一律按 purpose 过滤，两套验证码不会互相顶掉。
const (
	EmailCodePurposeVerifyEmail = "verify_email"
	EmailCodePurposeStepUp      = "step_up"
	// 异地登录验证（票 25）：与 step_up 共用一张表，按 purpose 隔离。
	EmailCodePurposeLoginRegion = "login_region"
)

// EmailCode 是邮箱验证码（system-design 1.1 email_codes）。
// 只存 Argon2id 散列，明文只出现在邮件里；一次性，限制尝试次数。
// Purpose 区分注册激活（verify_email）与高危操作二次验证（step_up）；
// LoginSessionID 只对 step_up 有意义，锁定验证码绑定的登录会话。
type EmailCode struct {
	ID             string     `gorm:"column:id;primaryKey;size:36"`
	UserID         string     `gorm:"column:user_id;size:36;not null"`
	CodeHash       string     `gorm:"column:code_hash;size:255;not null"`
	Attempts       int        `gorm:"column:attempts;not null"`
	Purpose        string     `gorm:"column:purpose;size:32;not null;default:verify_email"`
	LoginSessionID string     `gorm:"column:login_session_id;size:36;not null;default:''"`
	ExpiresAt      time.Time  `gorm:"column:expires_at;not null"`
	ConsumedAt     *time.Time `gorm:"column:consumed_at"`
	CreatedAt      time.Time  `gorm:"column:created_at;not null"`
}
