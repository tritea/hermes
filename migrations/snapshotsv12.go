// Package migrations 的版本 12 模型快照：只列该版本涉及的表。
// AutoMigrate 只加列不删列：user_settings 补一轮结束提醒的在场阈值列（票 14）。
package migrations

import "time"

// s12UserSetting 是版本 12 时点的 user_settings 快照：在版本 9 的基础上补
// turn_notice_idle_minutes（一轮结束提醒的在场阈值，默认 10 分钟，0 = 每轮
// 都提醒，上界 1440）。
type s12UserSetting struct {
	UserID                string    `gorm:"column:user_id;size:36;primaryKey"`
	NotifyEmail           bool      `gorm:"column:notify_email;not null;default:false"`
	NotifyPush            bool      `gorm:"column:notify_push;not null;default:false"`
	NotifyHourlyCap       int       `gorm:"column:notify_hourly_cap;not null;default:30"`
	GraceSeconds          int       `gorm:"column:grace_seconds;not null;default:15"`
	WaitSeconds           int       `gorm:"column:wait_seconds;not null;default:300"`
	PresenceSeconds       int       `gorm:"column:presence_seconds;not null;default:300"`
	FollowupSeconds       int       `gorm:"column:followup_seconds;not null;default:60"`
	DenyOnTimeout         bool      `gorm:"column:deny_on_timeout;not null;default:false"`
	DenyMessage           string    `gorm:"column:deny_message;size:500;not null;default:''"`
	InstructionTTLHours   int       `gorm:"column:instruction_ttl_hours;not null;default:72"`
	Locale                string    `gorm:"column:locale;size:16;not null;default:zh-CN"`
	QuietStart            string    `gorm:"column:quiet_start;size:5;not null;default:''"`
	QuietEnd              string    `gorm:"column:quiet_end;size:5;not null;default:''"`
	QuietTZ               string    `gorm:"column:quiet_tz;size:64;not null;default:Asia/Shanghai"`
	MutedTokenIDs         string    `gorm:"column:muted_token_ids;type:text;not null;default:'[]'"`
	NearTimeoutReminder   bool      `gorm:"column:near_timeout_reminder;not null;default:true"`
	RejectTemplates       []byte    `gorm:"column:reject_templates"`
	InstructionTemplates  []byte    `gorm:"column:instruction_templates"`
	TurnNoticeIdleMinutes int       `gorm:"column:turn_notice_idle_minutes;not null;default:10"`
	UpdatedAt             time.Time `gorm:"column:updated_at;not null"`
	CreatedAt             time.Time `gorm:"column:created_at;not null"`
}

func (s12UserSetting) TableName() string { return "user_settings" }
