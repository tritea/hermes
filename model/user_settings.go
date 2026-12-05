package model

import "time"

// UserSettings 是用户设置（system-design 1.3 user_settings），
// user_id 为主键。注册时创建默认行。
type UserSettings struct {
	UserID              string    `gorm:"column:user_id;primaryKey;size:36"`
	NotifyEmail         bool      `gorm:"column:notify_email;not null"`
	NotifyPush          bool      `gorm:"column:notify_push;not null"`
	NotifyHourlyCap     int       `gorm:"column:notify_hourly_cap;not null;default:30"`
	GraceSeconds        int       `gorm:"column:grace_seconds;not null"`
	WaitSeconds         int       `gorm:"column:wait_seconds;not null"`
	PresenceSeconds     int       `gorm:"column:presence_seconds;not null"` // ADR-0007：已停用，列保留
	FollowupSeconds     int       `gorm:"column:followup_seconds;not null"`
	DenyOnTimeout       bool      `gorm:"column:deny_on_timeout;not null"`
	DenyMessage         string    `gorm:"column:deny_message;size:500;not null"`
	InstructionTTLHours int       `gorm:"column:instruction_ttl_hours;not null"`
	Locale              string    `gorm:"column:locale;size:16;not null"`
	UpdatedAt           time.Time `gorm:"column:updated_at;not null"`
	CreatedAt           time.Time `gorm:"column:created_at;not null"`
}

// 通知节流上限的默认值与取值范围（ADR-0007：每渠道每小时 10 到 200 条，
// 默认 30）。model.NotificationThrottlePerHour 是同一个默认值。
const (
	NotifyHourlyCapMin     = 10
	NotifyHourlyCapMax     = 200
	NotifyHourlyCapDefault = NotificationThrottlePerHour
)

// SettingsPatch 是一次部分设置更新：非 nil 的字段会被写库（api.md 第 10
// 节 PATCH /settings 的“部分字段”）。取值范围的校验在 services 层做；
// 仓储只把合法的变更落到列上。
type SettingsPatch struct {
	NotifyEmail         *bool
	NotifyPush          *bool
	NotifyHourlyCap     *int
	GraceSeconds        *int
	WaitSeconds         *int
	FollowupSeconds     *int
	DenyOnTimeout       *bool
	DenyMessage         *string
	InstructionTTLHours *int
	Locale              *string
}

// IsEmpty 报告 patch 是否没有任何变更：空 patch 的更新被拒绝，
// 与空 patch 的状态转换同一态度。
func (p SettingsPatch) IsEmpty() bool {
	return p.NotifyEmail == nil && p.NotifyPush == nil &&
		p.NotifyHourlyCap == nil && p.GraceSeconds == nil && p.WaitSeconds == nil &&
		p.FollowupSeconds == nil && p.DenyOnTimeout == nil && p.DenyMessage == nil &&
		p.InstructionTTLHours == nil && p.Locale == nil
}

// ChangedFields 返回本次更新的字段名列表（审计 meta 用）：
// 名字与 API 视图里的 JSON 键一致。
func (p SettingsPatch) ChangedFields() []string {
	names := make([]string, 0, 10)
	pair := func(set bool, name string) {
		if set {
			names = append(names, name)
		}
	}
	pair(p.NotifyEmail != nil, "notify_email")
	pair(p.NotifyPush != nil, "notify_push")
	pair(p.NotifyHourlyCap != nil, "notify_hourly_cap")
	pair(p.GraceSeconds != nil, "grace_seconds")
	pair(p.WaitSeconds != nil, "wait_seconds")
	pair(p.FollowupSeconds != nil, "followup_seconds")
	pair(p.DenyOnTimeout != nil, "deny_on_timeout")
	pair(p.DenyMessage != nil, "deny_message")
	pair(p.InstructionTTLHours != nil, "instruction_ttl_hours")
	pair(p.Locale != nil, "locale")
	return names
}
