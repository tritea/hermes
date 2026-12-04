// Package migrations 的版本 3 模型快照：只列该版本涉及的表。
// AutoMigrate 只加列不删列，给 requests 补上 decision_via。
package migrations

import "time"

// s3Request 是版本 3 时点的 requests 快照：在版本 1 的基础上补
// decision_via（决策来源：web | api | system，system 是超时拒绝）。
type s3Request struct {
	ID              string     `gorm:"column:id;size:36;primaryKey"`
	UserID          string     `gorm:"column:user_id;size:36;index;not null"`
	ClaudeSessionID string     `gorm:"column:claude_session_id;size:36;index;not null"`
	Kind            string     `gorm:"column:kind;size:16;not null"`
	Status          string     `gorm:"column:status;size:16;not null;default:pending;index"`
	HookEvent       string     `gorm:"column:hook_event;size:64;not null"`
	ToolName        string     `gorm:"column:tool_name;size:128;not null;default:''"`
	Summary         string     `gorm:"column:summary;size:200;not null;default:''"`
	Content         []byte     `gorm:"column:content"`
	RiskFlags       []string   `gorm:"column:risk_flags;serializer:json;type:json"`
	GraceUntil      *time.Time `gorm:"column:grace_until"`
	WaitUntil       *time.Time `gorm:"column:wait_until;index"`
	DecidedAt       *time.Time `gorm:"column:decided_at"`
	DecisionType    string     `gorm:"column:decision_type;size:16;not null;default:''"`
	DecisionVia     string     `gorm:"column:decision_via;size:16;not null;default:''"`
	DecisionMessage []byte     `gorm:"column:decision_message"`
	Answers         []byte     `gorm:"column:answers"`
	RespondedAt     *time.Time `gorm:"column:responded_at"`
	ResponseStatus  string     `gorm:"column:response_status;size:16;not null;default:''"`
	CreatedAt       time.Time  `gorm:"column:created_at;not null"`
}

func (s3Request) TableName() string { return "requests" }
