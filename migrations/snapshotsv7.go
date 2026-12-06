// Package migrations 的版本 7 模型快照：只列该版本涉及的表。
// AutoMigrate 只加列不删列：claude_sessions 补 title（用户自定义的会话
// 标题，票 P2-02）。
package migrations

import "time"

// s7ClaudeSession 是版本 7 时点的 claude_sessions 快照：在版本 1 的基础上
// 补 title（UserPromptSubmit 载荷的 session_title，只在用户自定义了标题
// 时出现；票 P2-02）。
type s7ClaudeSession struct {
	ID                string     `gorm:"column:id;size:36;primaryKey"`
	UserID            string     `gorm:"column:user_id;size:36;index;not null"`
	APITokenID        string     `gorm:"column:api_token_id;size:36;uniqueIndex:ux_claude_sessions;not null"`
	SessionKey        string     `gorm:"column:session_key;size:128;uniqueIndex:ux_claude_sessions;not null"`
	AgentID           string     `gorm:"column:agent_id;size:128;uniqueIndex:ux_claude_sessions;not null;default:''"`
	CWD               string     `gorm:"column:cwd;size:512;not null;default:''"`
	ProjectName       string     `gorm:"column:project_name;size:255;not null;default:''"`
	Title             string     `gorm:"column:title;size:255;not null;default:''"`
	Model             string     `gorm:"column:model;size:128;not null;default:''"`
	PermissionMode    string     `gorm:"column:permission_mode;size:64;not null;default:''"`
	State             string     `gorm:"column:state;size:16;not null;default:running"`
	LastLocalPromptAt *time.Time `gorm:"column:last_local_prompt_at"`
	LastEventAt       *time.Time `gorm:"column:last_event_at"`
	FollowupUntil     *time.Time `gorm:"column:followup_until"`
	FirstSeenAt       time.Time  `gorm:"column:first_seen_at;not null"`
	EndedAt           *time.Time `gorm:"column:ended_at"`
	CreatedAt         time.Time  `gorm:"column:created_at;not null"`
}

func (s7ClaudeSession) TableName() string { return "claude_sessions" }
