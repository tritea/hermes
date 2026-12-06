// Package migrations 的版本 6 模型快照：只列该版本涉及的表。
// AutoMigrate 只加列不删列：requests 补复合索引（P2-01）。列定义与
// 版本 3 的 requests 快照一致，只加索引标签。
package migrations

import "time"

// s6Request 是版本 6 时点的 requests 快照：列与版本 3 一致，补两个复合
// 索引（查询形状：属主 + 状态 + 时间、属主 + 会话 + 时间）。
type s6Request struct {
	ID              string     `gorm:"column:id;size:36;primaryKey"`
	UserID          string     `gorm:"column:user_id;size:36;not null;index:idx_requests_user_status_created_at,priority:1;index:idx_requests_user_session_created_at,priority:1"`
	ClaudeSessionID string     `gorm:"column:claude_session_id;size:36;not null;index;index:idx_requests_user_session_created_at,priority:2"`
	Kind            string     `gorm:"column:kind;size:16;not null"`
	Status          string     `gorm:"column:status;size:16;not null;default:pending;index;index:idx_requests_user_status_created_at,priority:2"`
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
	CreatedAt       time.Time  `gorm:"column:created_at;not null;index:idx_requests_user_status_created_at,priority:3;index:idx_requests_user_session_created_at,priority:3"`
}

func (s6Request) TableName() string { return "requests" }

// s6ClaudeSession 是版本 6 时点的 claude_sessions 快照：列与版本 1 一致，
// 补一个（属主 + 上报接入）复合索引——按接入筛选请求历史的查询形状。
type s6ClaudeSession struct {
	ID                string     `gorm:"column:id;size:36;primaryKey"`
	UserID            string     `gorm:"column:user_id;size:36;not null;index:idx_claude_sessions_user_token,priority:1"`
	APITokenID        string     `gorm:"column:api_token_id;uniqueIndex:ux_claude_sessions;index:idx_claude_sessions_user_token,priority:2;not null"`
	SessionKey        string     `gorm:"column:session_key;size:128;uniqueIndex:ux_claude_sessions;not null"`
	AgentID           string     `gorm:"column:agent_id;size:128;uniqueIndex:ux_claude_sessions;not null;default:''"`
	CWD               string     `gorm:"column:cwd;size:512;not null;default:''"`
	ProjectName       string     `gorm:"column:project_name;size:255;not null;default:''"`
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

func (s6ClaudeSession) TableName() string { return "claude_sessions" }
