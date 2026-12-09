package model

import "time"

// AgentMessage 是远程代理通道的一条会话消息（system-design 的
// agent_messages，票 01、ADR-0013）。claude_session_id 引用 claude_sessions
// 的行 ID（与 hook_events.claude_session_id 同一语义）；seq 是服务端按会话
// 分配的自增序号，唯一约束 (claude_session_id, seq) 是重放不落第二行的
// 最后一道闸；text 记录级加密（repository/codec，与 request.body 同做法）。
type AgentMessage struct {
	ID              string    `gorm:"column:id;primaryKey;size:36"`
	ClaudeSessionID string    `gorm:"column:claude_session_id;index;uniqueIndex:ux_agent_messages,priority:1;not null"`
	Seq             int64     `gorm:"column:seq;not null;uniqueIndex:ux_agent_messages,priority:2"`
	Role            string    `gorm:"column:role;size:16;not null"`
	ContentType     string    `gorm:"column:content_type;size:16;not null"`
	Text            []byte    `gorm:"column:text"`
	CreatedAt       time.Time `gorm:"column:created_at;not null"`
}

// TableName 指定表名：agent_messages，不采用 GORM 的复数推断。
func (AgentMessage) TableName() string { return "agent_messages" }

// 消息角色与内容类型的封闭词汇（spec 第 3 节拍板 4）。封闭词汇只增不改：
// image 只进词汇预留，本票没有任何处理逻辑。
const (
	AgentMessageRoleUser      = "user"
	AgentMessageRoleAssistant = "assistant"
	AgentMessageRoleSystem    = "system"

	AgentMessageContentTypeText  = "text"
	AgentMessageContentTypeImage = "image"
)

// IsValidAgentMessageRole 报告角色是否在封闭词汇内。
func IsValidAgentMessageRole(role string) bool {
	switch role {
	case AgentMessageRoleUser, AgentMessageRoleAssistant, AgentMessageRoleSystem:
		return true
	}
	return false
}

// IsValidAgentMessageContentType 报告内容类型是否在封闭词汇内。
func IsValidAgentMessageContentType(ct string) bool {
	switch ct {
	case AgentMessageContentTypeText, AgentMessageContentTypeImage:
		return true
	}
	return false
}

// ValidateAgentMessage 校验一条消息的角色与内容类型，返回问题列表；
// 空列表表示合法。代理通道入口用它拒绝封闭词汇之外的取值。
func ValidateAgentMessage(role, contentType string) []FieldIssue {
	var issues []FieldIssue
	if !IsValidAgentMessageRole(role) {
		issues = append(issues, FieldIssue{Field: "role", Rule: "oneof"})
	}
	if !IsValidAgentMessageContentType(contentType) {
		issues = append(issues, FieldIssue{Field: "content_type", Rule: "oneof"})
	}
	return issues
}
