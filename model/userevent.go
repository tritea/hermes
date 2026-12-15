package model

import "time"

// UserEvent 是单个用户事件流里的一条事件（system-design 1.2 user_events）：
// 供长轮询按游标增量消费。主键是 (user_id, seq)，没有 id 列。
// Payload 只放摘要视图，绝不放加密字段或任何敏感内容——它是推给
// 网页长轮询的数据，泄漏面按“可能被看到”设计（system-design 第 4 节）。
type UserEvent struct {
	UserID    string         `gorm:"column:user_id;primaryKey;size:36"`
	Seq       int64          `gorm:"column:seq;primaryKey"`
	Type      string         `gorm:"column:type;size:64;not null"`
	RefID     string         `gorm:"column:ref_id;size:36;not null;default:''"`
	Payload   map[string]any `gorm:"column:payload;serializer:json;type:json"`
	CreatedAt time.Time      `gorm:"column:created_at;not null"`
}

// TableName 指定表名：user_events（system-design 1.2）。
func (UserEvent) TableName() string { return "user_events" }

// UserEventType 是事件类型的封闭词汇（api.md 第 9 节）。
// 新增类型要同时更新 api.md 第 9 节与本表。
type UserEventType string

const (
	// UserEventRequestCreated 新请求已创建，payload 是请求的摘要视图。
	UserEventRequestCreated UserEventType = "request.created"
	// UserEventRequestUpdated 请求状态或剩余时间有变化，payload 是请求的摘要视图。
	UserEventRequestUpdated UserEventType = "request.updated"
	// UserEventNoticeCreated 新提醒，payload 是提醒的摘要视图。
	UserEventNoticeCreated UserEventType = "notice.created"
	// UserEventNoticeUpdated 提醒状态有变化（标记已读、值守等待结束），
	// payload 是提醒的摘要视图（票 08，spec 4.7）——与 notice.created
	// 同形，不含加密正文。
	UserEventNoticeUpdated UserEventType = "notice.updated"
	// UserEventSessionUpdated 会话状态有变化，payload 是会话的摘要视图。
	UserEventSessionUpdated UserEventType = "session.updated"
	// UserEventInstructionUpdated 指令状态有变化，payload 是指令对象。
	UserEventInstructionUpdated UserEventType = "instruction.updated"
	// UserEventAgentMessage 远程代理会话有新消息落库（票 01、ADR-0013）。
	// payload 只带 claude_session_id 与 max_seq（轻量信号）：客户端按
	// REST 增量接口按 seq 拉取，事件本身不带消息内容。
	UserEventAgentMessage UserEventType = "agent.message"
	// UserEventAgentMessageRejected 远程助手拒绝了 message.send（票 27）：
	// payload {claude_session_id, code}，code 是封闭词汇（agent/reject.go）。
	// 网页据此把仍等待回执的回显从“发送中”切到“未送达：<原因>”。
	UserEventAgentMessageRejected UserEventType = "agent.message_rejected"
	// UserEventAgentSessionRejected 远程助手拒绝了 session.start / session.resume
	// （票 27）：payload {claude_session_id, code}。对应会话行已被服务器标
	// ended，网页据此收敛状态徽标并提示原因。
	UserEventAgentSessionRejected UserEventType = "agent.session_rejected"
	// UserEventAgentSessionEnded 服务端主动结束（票 35）：代理连接下线时
	// 服务器把该 Token 名下未结束的 running/waiting 行标 ended（票 02 写库
	// 语义不变），对每条被结束的行发布本事件。payload 只带
	// {claude_session_id}（会话行 ID，与 agent.session_rejected 同形但不带
	// code——不是拒绝语义，前端不 toast）。离线结束后不再有任何轮次信号，
	// 打开中的网页据此静默重拉详情与列表，收敛“已结束”。
	UserEventAgentSessionEnded UserEventType = "agent.session_ended"
)

// ValidUserEventType 报告类型是否在封闭词汇内。边界校验用：
// Append 在写入前拒绝词汇之外的类型。
func ValidUserEventType(t string) bool {
	switch UserEventType(t) {
	case UserEventRequestCreated,
		UserEventRequestUpdated,
		UserEventNoticeCreated,
		UserEventNoticeUpdated,
		UserEventSessionUpdated,
		UserEventInstructionUpdated,
		UserEventAgentMessage,
		UserEventAgentMessageRejected,
		UserEventAgentSessionRejected,
		UserEventAgentSessionEnded:
		return true
	}
	return false
}
