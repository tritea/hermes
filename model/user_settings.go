package model

import (
	"encoding/json"
	"time"
)

// UserSettings 是用户设置（system-design 1.3 user_settings），
// user_id 为主键。注册时创建默认行。
type UserSettings struct {
	UserID              string `gorm:"column:user_id;primaryKey;size:36"`
	NotifyEmail         bool   `gorm:"column:notify_email;not null"`
	NotifyPush          bool   `gorm:"column:notify_push;not null"`
	NotifyHourlyCap     int    `gorm:"column:notify_hourly_cap;not null;default:30"`
	GraceSeconds        int    `gorm:"column:grace_seconds;not null"`
	WaitSeconds         int    `gorm:"column:wait_seconds;not null"`
	PresenceSeconds     int    `gorm:"column:presence_seconds;not null"` // ADR-0007：已停用，列保留
	FollowupSeconds     int    `gorm:"column:followup_seconds;not null"`
	DenyOnTimeout       bool   `gorm:"column:deny_on_timeout;not null"`
	DenyMessage         string `gorm:"column:deny_message;size:500;not null"`
	InstructionTTLHours int    `gorm:"column:instruction_ttl_hours;not null"`
	Locale              string `gorm:"column:locale;size:16;not null"`
	// 通知策略（票 P2-03）：静默时段用用户时区的 HH:MM 表示，任一为空即
	// 关闭；静音来源是 API Token ID 的 JSON 文本数组（只影响通知，不改
	// 等待与决策）；临近超时提醒默认开启。
	QuietStart          string `gorm:"column:quiet_start;size:5;not null;default:''"`
	QuietEnd            string `gorm:"column:quiet_end;size:5;not null;default:''"`
	QuietTZ             string `gorm:"column:quiet_tz;size:64;not null;default:Asia/Shanghai"`
	MutedTokenIDs       string `gorm:"column:muted_token_ids;type:text;not null;default:'[]'"`
	NearTimeoutReminder bool   `gorm:"column:near_timeout_reminder;not null;default:true"`
	// RejectTemplates / InstructionTemplates 是快捷文案模板（票 P2-04）：
	// 落库是 JSON 数组的密文，仓储读出后解成明文 JSON，服务层再解码成
	// []string。空值按“没有模板”处理。
	RejectTemplates      []byte `gorm:"column:reject_templates"`
	InstructionTemplates []byte `gorm:"column:instruction_templates"`
	// 一轮结束提醒的在场阈值（票 14）：轮结束距该会话最后一条 user 消息
	// 超过该分钟数才建提醒（用户可能已离开）；0 = 每轮都提醒。
	TurnNoticeIdleMinutes int       `gorm:"column:turn_notice_idle_minutes;not null;default:10"`
	UpdatedAt             time.Time `gorm:"column:updated_at;not null"`
	CreatedAt             time.Time `gorm:"column:created_at;not null"`
}

// MutedTokenIDList 解析静音来源的 JSON 文本；坏数据按空列表处理
// （分发的兜底：宁可多发一条，不因坏设置卡住通知）。
func (s UserSettings) MutedTokenIDList() []string {
	if s.MutedTokenIDs == "" {
		return []string{}
	}
	var ids []string
	if err := json.Unmarshal([]byte(s.MutedTokenIDs), &ids); err != nil {
		return []string{}
	}
	if ids == nil {
		return []string{}
	}
	return ids
}

// EncodeMutedTokenIDs 把静音来源列表编码成列上的 JSON 文本（空列表是
// "[]"，不是空串——与列默认值一致）。
func EncodeMutedTokenIDs(ids []string) (string, error) {
	if ids == nil {
		ids = []string{}
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// 通知节流上限的默认值与取值范围（ADR-0007：每渠道每小时 10 到 200 条，
// 默认 30）。model.NotificationThrottlePerHour 是同一个默认值。
const (
	NotifyHourlyCapMin     = 10
	NotifyHourlyCapMax     = 200
	NotifyHourlyCapDefault = NotificationThrottlePerHour
)

// 一轮结束提醒在场阈值的默认值与上界（票 14）：默认 10 分钟，0 = 每轮都
// 提醒，上界 1440（一天）。
const (
	TurnNoticeIdleMinutesDefault = 10
	TurnNoticeIdleMinutesMax     = 1440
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
	// 通知策略（票 P2-03）：静音来源以列表形式进入 patch，仓储负责编码。
	QuietStart          *string
	QuietEnd            *string
	QuietTZ             *string
	MutedTokenIDs       *[]string
	NearTimeoutReminder *bool
	// 快捷文案模板（票 P2-04）：服务层校验后编码成 JSON，仓储负责加密。
	RejectTemplates      *[]byte
	InstructionTemplates *[]byte
	// 一轮结束提醒的在场阈值（票 14）。
	TurnNoticeIdleMinutes *int
}

// IsEmpty 报告 patch 是否没有任何变更：空 patch 的更新被拒绝，
// 与空 patch 的状态转换同一态度。
func (p SettingsPatch) IsEmpty() bool {
	return p.NotifyEmail == nil && p.NotifyPush == nil &&
		p.NotifyHourlyCap == nil && p.GraceSeconds == nil && p.WaitSeconds == nil &&
		p.FollowupSeconds == nil && p.DenyOnTimeout == nil && p.DenyMessage == nil &&
		p.InstructionTTLHours == nil && p.Locale == nil &&
		p.QuietStart == nil && p.QuietEnd == nil && p.QuietTZ == nil &&
		p.MutedTokenIDs == nil && p.NearTimeoutReminder == nil &&
		p.RejectTemplates == nil && p.InstructionTemplates == nil &&
		p.TurnNoticeIdleMinutes == nil
}

// ChangedFields 返回本次更新的字段名列表（审计 meta 用）：
// 名字与 API 视图里的 JSON 键一致。
func (p SettingsPatch) ChangedFields() []string {
	names := make([]string, 0, 18)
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
	pair(p.QuietStart != nil, "quiet_start")
	pair(p.QuietEnd != nil, "quiet_end")
	pair(p.QuietTZ != nil, "quiet_tz")
	pair(p.MutedTokenIDs != nil, "muted_token_ids")
	pair(p.NearTimeoutReminder != nil, "near_timeout_reminder")
	pair(p.RejectTemplates != nil, "reject_templates")
	pair(p.InstructionTemplates != nil, "instruction_templates")
	pair(p.TurnNoticeIdleMinutes != nil, "turn_notice_idle_minutes")
	return names
}
