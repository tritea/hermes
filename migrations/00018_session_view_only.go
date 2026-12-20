// 版本 18：claude_sessions 补只读跟随行两列（票 65，spec 决策 79）：
// follows_session_id（可空，指向原本机行；电脑条目的跟随行为空）与
// view_only（布尔，默认否；所有“这是跟随行”的判定一律看它）。索引
// ix_claude_sessions_follows 供按本机行找回跟随行。AutoMigrate 只加列
// 不删列（ADR-0003）。文件名前缀就是版本号；只向前迁移。
package migrations

import (
	"context"
	"database/sql"
	"time"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00018, nil) // down 为 nil：只向前
}

func up00018(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx, &s18ClaudeSession{})
}

// s18ClaudeSession 是版本 18 时点的 claude_sessions 快照：版本 16 的全部列
// + 只读跟随两列 follows_session_id（可空）与 view_only（非空默认假）。
type s18ClaudeSession struct {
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
	FollowsSessionID  string     `gorm:"column:follows_session_id;size:36;index:ix_claude_sessions_follows;default:null"`
	ViewOnly          bool       `gorm:"column:view_only;not null;default:false"`
}

func (s18ClaudeSession) TableName() string { return "claude_sessions" }
