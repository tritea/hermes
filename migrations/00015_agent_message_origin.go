// 版本 15：agent_messages 补 origin 列（票 33）：消息来源标注（封闭词汇
// 只增不改）——local_window 是接管后被本机旧窗口写入、由代理监视补传的
// 消息，网页据此渲染“本机窗口”徽标；空=实时会话流（存量行按列默认 ”）。
// AutoMigrate 只加列不删列（ADR-0003）。文件名前缀就是版本号；只向前迁移。
package migrations

import (
	"context"
	"database/sql"
	"time"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00015, nil) // down 为 nil：只向前
}

func up00015(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx, &s15AgentMessage{})
}

// 版本 15 时点的 agent_messages 快照：版本 11 的全部列 + 版本 15 的来源标
// 注列 origin（空=实时会话流；local_window=本机旧窗口写入的补传）。
type s15AgentMessage struct {
	ID              string    `gorm:"column:id;primaryKey;size:36"`
	ClaudeSessionID string    `gorm:"column:claude_session_id;index;uniqueIndex:ux_agent_messages,priority:1;not null"`
	Seq             int64     `gorm:"column:seq;not null;uniqueIndex:ux_agent_messages,priority:2"`
	Role            string    `gorm:"column:role;size:16;not null"`
	ContentType     string    `gorm:"column:content_type;size:16;not null"`
	Text            []byte    `gorm:"column:text"`
	CreatedAt       time.Time `gorm:"column:created_at;not null"`
	Origin          string    `gorm:"column:origin;size:32;not null;default:''"`
}

func (s15AgentMessage) TableName() string { return "agent_messages" }
