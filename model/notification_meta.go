package model

// RequestNotificationMeta 是通知分发发送请求类通知需要的源字段：
// 全部是纯文本列，取用时不解密任何内容（邮件与推送只放摘要）。
type RequestNotificationMeta struct {
	Status    string // pending 之外都是终态：终态即取消通知（15 秒宽限）
	ToolName  string
	Summary   string // 不超过 200 字符的纯文本摘要（system-design 1.2）
	TokenName string // 上报 Token 的名称，经会话行追溯（requests 不存 api_token_id）
}

// NoticeNotificationMeta 是通知分发发送提醒类通知需要的源字段。
// Kind 用来分派邮件主题（票 P2-02）：turn_failed 与 permission_prompt_seen
// 的主题不再是“一轮工作结束”。
type NoticeNotificationMeta struct {
	Title string
	Kind  string
}
