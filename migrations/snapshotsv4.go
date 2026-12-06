// Package migrations 的版本 4 模型快照：只列该版本涉及的表。
// AutoMigrate 只加列不删列：api_tokens 补值守策略三列，
// user_settings 补通知节流上限（ADR-0007）。
package migrations

import "time"

// s4APIToken 是版本 4 时点的 api_tokens 快照：在版本 1 的基础上补
// watch_mode（值守开关）、event_policy（逐事件接入，JSON 文本，
// 缺省键视为接入）与 stop_hold_seconds（挂起时长，默认 60）。
type s4APIToken struct {
	ID              string     `gorm:"column:id;size:36;primaryKey"`
	UserID          string     `gorm:"column:user_id;size:36;index;not null"`
	Name            string     `gorm:"column:name;size:64;not null"`
	PublicID        string     `gorm:"column:public_id;size:16;uniqueIndex;not null"`
	SecretHash      []byte     `gorm:"column:secret_hash;not null"`
	Purpose         string     `gorm:"column:purpose;size:16;not null;default:hooks"`
	WatchMode       bool       `gorm:"column:watch_mode;not null;default:false"`
	EventPolicy     string     `gorm:"column:event_policy;type:text;not null;default:''"`
	StopHoldSeconds int        `gorm:"column:stop_hold_seconds;not null;default:60"`
	LastUsedAt      *time.Time `gorm:"column:last_used_at"`
	LastUsedIP      string     `gorm:"column:last_used_ip;size:64;not null;default:''"`
	RevokedAt       *time.Time `gorm:"column:revoked_at"`
	ExpiresAt       *time.Time `gorm:"column:expires_at"`
	CreatedAt       time.Time  `gorm:"column:created_at;not null"`
}

func (s4APIToken) TableName() string { return "api_tokens" }

// s4UserSetting 是版本 4 时点的 user_settings 快照：在版本 1 的基础上补
// notify_hourly_cap（每渠道每小时通知节流上限，默认 30）。presence_seconds
// 列保留但已停止使用（ADR-0007）。
type s4UserSetting struct {
	UserID              string    `gorm:"column:user_id;size:36;primaryKey"`
	NotifyEmail         bool      `gorm:"column:notify_email;not null;default:false"`
	NotifyPush          bool      `gorm:"column:notify_push;not null;default:false"`
	NotifyHourlyCap     int       `gorm:"column:notify_hourly_cap;not null;default:30"`
	GraceSeconds        int       `gorm:"column:grace_seconds;not null;default:15"`
	WaitSeconds         int       `gorm:"column:wait_seconds;not null;default:300"`
	PresenceSeconds     int       `gorm:"column:presence_seconds;not null;default:300"`
	FollowupSeconds     int       `gorm:"column:followup_seconds;not null;default:60"`
	DenyOnTimeout       bool      `gorm:"column:deny_on_timeout;not null;default:false"`
	DenyMessage         string    `gorm:"column:deny_message;size:500;not null;default:''"`
	InstructionTTLHours int       `gorm:"column:instruction_ttl_hours;not null;default:72"`
	Locale              string    `gorm:"column:locale;size:16;not null;default:zh-CN"`
	UpdatedAt           time.Time `gorm:"column:updated_at;not null"`
	CreatedAt           time.Time `gorm:"column:created_at;not null"`
}

func (s4UserSetting) TableName() string { return "user_settings" }
