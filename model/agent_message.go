package model

import (
	"regexp"
	"strings"
	"time"
)

// AgentMessage 是远程代理通道的一条会话消息（system-design 的
// agent_messages，票 01、ADR-0013）。claude_session_id 引用 claude_sessions
// 的行 ID（与 hook_events.claude_session_id 同一语义）；seq 是服务端按会话
// 分配的自增序号，唯一约束 (claude_session_id, seq) 是重放不落第二行的
// 最后一道闸；text 记录级加密（repository/codec，与 request.body 同做法）。
type AgentMessage struct {
	ID              string    `gorm:"column:id;primaryKey;size:36"`
	ClaudeSessionID string    `gorm:"column:claude_session_id;index;uniqueIndex:ux_agent_messages,priority:1;uniqueIndex:ux_agent_messages_uuid,priority:1;not null"`
	Seq             int64     `gorm:"column:seq;not null;uniqueIndex:ux_agent_messages,priority:2"`
	Role            string    `gorm:"column:role;size:16;not null"`
	ContentType     string    `gorm:"column:content_type;size:16;not null"`
	Text            []byte    `gorm:"column:text"`
	CreatedAt       time.Time `gorm:"column:created_at;not null"`
	// Origin 是消息来源标注（票 33，封闭词汇只增不改）：空=实时会话流；
	// local_window=接管后被本机旧窗口写入、由代理监视补传的消息。空串是
	// 存量消息的默认（列默认 ''）。
	Origin string `gorm:"column:origin;size:32;not null;default:''"`
	// SourceUUID 是消息的幂等键（票 64，spec 决策 72）：记录行折算出的消息
	// 带 <uuid>#N、系统提示行带固定值；空=旧语义（无幂等键）。唯一索引
	// (claude_session_id, source_uuid) 是去重的最后一道闸：NULL 互不相等
	// （SQLite 与 PostgreSQL 同），旧语义消息按 NULL 落库互不冲突。
	SourceUUID string `gorm:"column:source_uuid;size:128;default:null;uniqueIndex:ux_agent_messages_uuid,priority:2"`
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

	// AgentMessageOriginLocalWindow 是 origin 封闭词汇（票 33）：接管后被
	// 本机旧窗口写入、由代理监视补传的消息（与 services/agentserver 的
	// MessageOriginLocalWindow 同值——帧契约与库内词汇各留一份，注释互指）。
	AgentMessageOriginLocalWindow = "local_window"

	// 工具步骤行的文本前缀（与 agent/upload.go 的文本契约同值，前端
	// chatToolSteps.ts 按同一组前缀识别）。工具结果以 role=user、
	// content_type=text 上传，不是用户提问；票 72 取最近用户消息时跳过。
	AgentMessageToolResultPrefix = "工具结果："
	AgentMessageToolErrorPrefix  = "工具出错："
)

// IsAgentMessageToolResultText 报告一条 role=user 消息是否工具结果摘要
// （“工具结果：/工具出错：”开头，票 72）。
func IsAgentMessageToolResultText(text string) bool {
	trimmed := strings.TrimSpace(text)
	return strings.HasPrefix(trimmed, AgentMessageToolResultPrefix) ||
		strings.HasPrefix(trimmed, AgentMessageToolErrorPrefix)
}

// AgentMessageSourceUUIDMaxLen 是消息 uuid 的最大长度（票 64）：列宽与入站
// 校验共用一个数。
const AgentMessageSourceUUIDMaxLen = 128

// sourceUUIDPattern 是消息 uuid 的字符集（票 64）：记录行 uuid 加 #N 后缀
// 与提示行的固定值都落在这个集合里。
var sourceUUIDPattern = regexp.MustCompile(`^[A-Za-z0-9:#._-]+$`)

// IsValidAgentMessageSourceUUID 报告消息 uuid 是否合法（票 64）：空串合法
// （缺省即旧语义）；否则 1–128 字符且只含字母数字与 : # . _ -。
func IsValidAgentMessageSourceUUID(s string) bool {
	if s == "" {
		return true
	}
	if len(s) > AgentMessageSourceUUIDMaxLen {
		return false
	}
	return sourceUUIDPattern.MatchString(s)
}

// IsValidAgentMessageOrigin 报告来源标注是否在封闭词汇内（空串合法：存量
// 消息与实时会话流都没有来源标注）。
func IsValidAgentMessageOrigin(origin string) bool {
	switch origin {
	case "", AgentMessageOriginLocalWindow:
		return true
	}
	return false
}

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

// ValidateAgentMessage 校验一条消息的角色与内容类型，返回问题列表；空列表
// 表示合法。代理通道入口用它拒绝封闭词汇之外的取值。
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
