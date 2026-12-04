package model

import "time"

// AuditEntry 是一条审计记录（system-design 1.3 audit_log）。
// UserID 是操作者：用户操作是用户自己，系统与命令行动作为空。
type AuditEntry struct {
	ID         string         `gorm:"column:id;primaryKey;size:36"`
	UserID     string         `gorm:"column:user_id;size:36;not null;default:''"`
	IP         string         `gorm:"column:ip;size:64;not null;default:''"`
	Action     string         `gorm:"column:action;size:64;not null"`
	TargetType string         `gorm:"column:target_type;size:32;not null;default:''"`
	TargetID   string         `gorm:"column:target_id;size:36;not null;default:''"`
	Meta       map[string]any `gorm:"column:meta;serializer:json;type:json"`
	CreatedAt  time.Time      `gorm:"column:created_at;not null"`
}

// TableName 指定表名：audit_log（system-design 1.3），不采用 GORM 的复数推断。
func (AuditEntry) TableName() string { return "audit_log" }
