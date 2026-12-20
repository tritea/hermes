// 版本 17：agent_messages 补消息幂等键 source_uuid（票 64，spec 决策 72）：
// 可空列 + 唯一索引 (claude_session_id, source_uuid)。NULL 互不相等（SQLite
// 与 PostgreSQL 同），旧语义消息（无 uuid）按 NULL 落库互不冲突；唯一索引
// 是并发去重的最后一道闸。AutoMigrate 只加列不删列（ADR-0003）。文件名
// 前缀就是版本号；只向前迁移。
package migrations

import (
	"context"
	"database/sql"
	"time"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00017, nil) // down 为 nil：只向前
}

func up00017(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx, &s17AgentMessage{})
}

// 版本 17 时点的 agent_messages 快照：版本 15 的全部列 + 版本 17 的幂等键
// 列 source_uuid（可空；空=旧语义）。
type s17AgentMessage struct {
	ID              string    `gorm:"column:id;primaryKey;size:36"`
	ClaudeSessionID string    `gorm:"column:claude_session_id;index;uniqueIndex:ux_agent_messages,priority:1;uniqueIndex:ux_agent_messages_uuid,priority:1;not null"`
	Seq             int64     `gorm:"column:seq;not null;uniqueIndex:ux_agent_messages,priority:2"`
	Role            string    `gorm:"column:role;size:16;not null"`
	ContentType     string    `gorm:"column:content_type;size:16;not null"`
	Text            []byte    `gorm:"column:text"`
	CreatedAt       time.Time `gorm:"column:created_at;not null"`
	Origin          string    `gorm:"column:origin;size:32;not null;default:''"`
	SourceUUID      string    `gorm:"column:source_uuid;size:128;default:null;uniqueIndex:ux_agent_messages_uuid,priority:2"`
}

func (s17AgentMessage) TableName() string { return "agent_messages" }
