// 版本 10 时点的 instructions 快照：在版本 1 的基础上补送达时机两列
// （ADR-0008）。正文等加密列的形态不变。

package migrations

import "time"

// s10Instruction 是版本 10 时点的 instructions 表快照。
type s10Instruction struct {
	ID               string     `gorm:"column:id;primaryKey;size:36"`
	UserID           string     `gorm:"column:user_id;size:36;index;not null"`
	ClaudeSessionID  string     `gorm:"column:claude_session_id;size:36;index;not null"`
	Body             []byte     `gorm:"column:body;not null"`
	BodyLen          int        `gorm:"column:body_len;not null;default:0"`
	Status           string     `gorm:"column:status;size:16;not null;default:queued;index"`
	CreatedVia       string     `gorm:"column:created_via;size:16;not null"`
	OnStop           bool       `gorm:"column:on_stop;not null;default:true"`
	OnPrompt         bool       `gorm:"column:on_prompt;not null;default:false"`
	ExpiresAt        time.Time  `gorm:"column:expires_at;not null"`
	DeliveredAt      *time.Time `gorm:"column:delivered_at"`
	DeliveredVia     string     `gorm:"column:delivered_via;size:16;not null;default:''"`
	DeliveredEventID string     `gorm:"column:delivered_event_id;size:36;not null;default:''"`
	CreatedAt        time.Time  `gorm:"column:created_at;not null"`
}

// TableName 指定表名。
func (s10Instruction) TableName() string { return "instructions" }
