// Package migrations 的版本 16 模型快照：claude_sessions 补 effort（远程
// 对话的推理强度，票 58）。版本 7 之后 claude_sessions 没有别的变更，快照
// 取版本 7 的全部列 + effort。
package migrations

import "time"

// s16ClaudeSession 是版本 16 时点的 claude_sessions 快照：版本 7 的全部列
// + 推理强度列 effort（--effort 的原样值；空 = 不带参数）。
type s16ClaudeSession struct {
	ID                string     `gorm:"column:id;size:36;primaryKey"`
	UserID            string     `gorm:"column:user_id;size:36;index;not null"`
	APITokenID        string     `gorm:"column:api_token_id;size:36;uniqueIndex:ux_claude_sessions;not null"`
	SessionKey        string     `gorm:"column:session_key;size:128;uniqueIndex:ux_claude_sessions;not null"`
	AgentID           string     `gorm:"column:agent_id;size:128;uniqueIndex:ux_claude_sessions;not null;default:''"`
	CWD               string     `gorm:"column:cwd;size:512;not null;default:''"`
	ProjectName       string     `gorm:"column:project_name;size:255;not null;default:''"`
	Title             string     `gorm:"column:title;size:255;not null;default:''"`
	Model             string     `gorm:"column:model;size:128;not null;default:''"`
	Effort            string     `gorm:"column:effort;size:16;not null;default:''"`
	PermissionMode    string     `gorm:"column:permission_mode;size:64;not null;default:''"`
	State             string     `gorm:"column:state;size:16;not null;default:running"`
	LastLocalPromptAt *time.Time `gorm:"column:last_local_prompt_at"`
	LastEventAt       *time.Time `gorm:"column:last_event_at"`
	FollowupUntil     *time.Time `gorm:"column:followup_until"`
	FirstSeenAt       time.Time  `gorm:"column:first_seen_at;not null"`
	EndedAt           *time.Time `gorm:"column:ended_at"`
	CreatedAt         time.Time  `gorm:"column:created_at;not null"`
}

func (s16ClaudeSession) TableName() string { return "claude_sessions" }
