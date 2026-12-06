// Package migrations 的版本 5 模型快照：只列该版本涉及的表。
// AutoMigrate 只加列不删列：notices 补 hold_ended_at（值守挂起到点）。
package migrations

import "time"

// s5Notice 是版本 5 时点的 notices 快照：在版本 1 的基础上补
// hold_ended_at（值守挂起结束时的时间点，可空；ADR-0007、票 02）。
type s5Notice struct {
	ID              string     `gorm:"column:id;size:36;primaryKey"`
	UserID          string     `gorm:"column:user_id;size:36;index;not null"`
	ClaudeSessionID string     `gorm:"column:claude_session_id;size:36;index;not null"`
	Kind            string     `gorm:"column:kind;size:32;not null;default:turn_finished"`
	Title           string     `gorm:"column:title;size:255;not null"`
	Body            []byte     `gorm:"column:body"`
	ReadAt          *time.Time `gorm:"column:read_at"`
	HoldEndedAt     *time.Time `gorm:"column:hold_ended_at"`
	CreatedAt       time.Time  `gorm:"column:created_at;not null"`
}

func (s5Notice) TableName() string { return "notices" }
