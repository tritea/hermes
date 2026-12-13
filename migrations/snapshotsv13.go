// Package migrations 的版本 13 模型快照：只列该版本涉及的表。
// AutoMigrate 只加列不删列：email_codes 补 purpose 与 login_session_id，
// login_sessions 补 step_up_verified_until，users 补 step_up_fail_count 与
// step_up_locked_until（票 26，高危操作邮箱二次验证）。
package migrations

import "time"

// s13EmailCode 是版本 13 时点的 email_codes 快照：在版本 1 的基础上补
// purpose（默认 verify_email，区分注册验证码与二次验证码）与
// login_session_id（step_up 验证码绑定的登录会话，非 step_up 为空串）。
type s13EmailCode struct {
	ID             string     `gorm:"column:id;size:36;primaryKey"`
	UserID         string     `gorm:"column:user_id;size:36;index;not null"`
	CodeHash       string     `gorm:"column:code_hash;size:255;not null"`
	Attempts       int        `gorm:"column:attempts;not null;default:0"`
	Purpose        string     `gorm:"column:purpose;size:32;not null;default:verify_email"`
	LoginSessionID string     `gorm:"column:login_session_id;size:36;not null;default:''"`
	ExpiresAt      time.Time  `gorm:"column:expires_at;not null"`
	ConsumedAt     *time.Time `gorm:"column:consumed_at"`
	CreatedAt      time.Time  `gorm:"column:created_at;not null"`
}

func (s13EmailCode) TableName() string { return "email_codes" }

// s13LoginSession 是版本 13 时点的 login_sessions 快照：在版本 1 的基础上
// 补 step_up_verified_until（当前登录通过邮箱安全验证后的解锁到期时间）。
type s13LoginSession struct {
	ID                  string     `gorm:"column:id;size:36;primaryKey"`
	UserID              string     `gorm:"column:user_id;size:36;index;not null"`
	FamilyID            string     `gorm:"column:family_id;size:36;index;not null"`
	RefreshHash         string     `gorm:"column:refresh_hash;size:64;uniqueIndex;not null"`
	UserAgent           string     `gorm:"column:user_agent;size:512;not null"`
	IP                  string     `gorm:"column:ip;size:64;not null"`
	LastSeenAt          time.Time  `gorm:"column:last_seen_at;not null"`
	ExpiresAt           time.Time  `gorm:"column:expires_at;not null"`
	RevokedAt           *time.Time `gorm:"column:revoked_at"`
	RevokeReason        string     `gorm:"column:revoke_reason;size:64;not null;default:''"`
	StepUpVerifiedUntil *time.Time `gorm:"column:step_up_verified_until"`
	CreatedAt           time.Time  `gorm:"column:created_at;not null"`
}

func (s13LoginSession) TableName() string { return "login_sessions" }

// s13User 是版本 13 时点的 users 快照：在版本 1 的基础上补账号级二次
// 验证失败计数与锁定到期时间。
type s13User struct {
	ID                string     `gorm:"column:id;size:36;primaryKey"`
	Email             string     `gorm:"column:email;size:255;uniqueIndex;not null"`
	PasswordHash      string     `gorm:"column:password_hash;size:255;not null"`
	Role              string     `gorm:"column:role;size:16;not null;default:user"`
	Status            string     `gorm:"column:status;size:16;not null;default:pending"`
	EmailVerifiedAt   *time.Time `gorm:"column:email_verified_at"`
	QuotaMaxTokens    *int       `gorm:"column:quota_max_tokens"`
	QuotaMaxHolds     *int       `gorm:"column:quota_max_holds"`
	StepUpFailCount   int        `gorm:"column:step_up_fail_count;not null;default:0"`
	StepUpLockedUntil *time.Time `gorm:"column:step_up_locked_until"`
	CreatedAt         time.Time  `gorm:"column:created_at;not null"`
	UpdatedAt         time.Time  `gorm:"column:updated_at;not null"`
}

func (s13User) TableName() string { return "users" }
