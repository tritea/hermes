// 版本 11 时点的 agent_messages 快照（票 01，ADR-0013）：全新表。
// seq 的每会话唯一约束 (claude_session_id, seq) 兼作 claude_session_id
// 查询的左前缀索引；再建一个单列索引是票内明确要求的冗余保险，代价可忽略。
// text 是记录级加密列，密文形态由 repository/codec 约定，快照只存 []byte。

package migrations

import "time"

// s11AgentMessage 是版本 11 时点的 agent_messages 表快照。
type s11AgentMessage struct {
	ID              string    `gorm:"column:id;primaryKey;size:36"`
	ClaudeSessionID string    `gorm:"column:claude_session_id;index;uniqueIndex:ux_agent_messages,priority:1;not null"`
	Seq             int64     `gorm:"column:seq;not null;uniqueIndex:ux_agent_messages,priority:2"`
	Role            string    `gorm:"column:role;size:16;not null"`
	ContentType     string    `gorm:"column:content_type;size:16;not null"`
	Text            []byte    `gorm:"column:text"`
	CreatedAt       time.Time `gorm:"column:created_at;not null"`
}

// TableName 指定表名。
func (s11AgentMessage) TableName() string { return "agent_messages" }
