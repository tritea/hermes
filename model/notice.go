package model

import (
	"strings"
	"time"
)

// Notice 是一条发给用户的提醒（system-design 1.2 notices）：目前只有
// turn_finished（一轮工作结束）。Body 在票 15 起按记录加密存储；
// repository/notice 负责加解密。
type Notice struct {
	ID              string `gorm:"column:id;primaryKey;size:36"`
	UserID          string `gorm:"column:user_id;size:36;index;not null"`
	ClaudeSessionID string `gorm:"column:claude_session_id;size:36;index;not null"`
	Kind            string `gorm:"column:kind;size:32;not null;default:turn_finished"`
	Title           string `gorm:"column:title;size:255;not null"`
	// Body 是 Claude 最后一条回复（最多 4000 字符，加密列），可空：
	// 到期清理把到保留期的正文置空，行与元数据保留（system-design 1.4）。
	Body   []byte     `gorm:"column:body"`
	ReadAt *time.Time `gorm:"column:read_at"`
	// HoldEndedAt 是值守挂起到点、等待已结束的时间点（ADR-0007、票 02）。
	// 非空表示这次 Stop 的挂起已因超时结束，页面据此标注“等待已结束”；
	// 指令续做或对端断开收尾的提醒保持为空。
	HoldEndedAt *time.Time `gorm:"column:hold_ended_at"`
	CreatedAt   time.Time  `gorm:"column:created_at;not null"`
}

// TableName 指定表名：notices（system-design 1.2）。
func (Notice) TableName() string { return "notices" }

// NoticeKindTurnFinished 是提醒类型的封闭词汇（system-design 1.2）。
// turn_failed 与 permission_prompt_seen 是票 P2-02 的两个附加提醒：
// 同样只提醒、不决策。
const (
	NoticeKindTurnFinished = "turn_finished"
	// NoticeKindTurnFailed 一轮工作因 API 报错异常结束（StopFailure）。
	NoticeKindTurnFailed = "turn_failed"
	// NoticeKindPermissionPromptSeen 本机出现了 Hermes 无法代答的确认弹窗
	// （Notification 的 permission_prompt 类型）。
	NoticeKindPermissionPromptSeen = "permission_prompt_seen"
)

// 提醒的构造规则（api.md 第 7 节、system-design 3.3）。
const (
	// NoticeBodyMaxChars 是提醒正文的字符上限（rune）：超出的截断。
	NoticeBodyMaxChars = 4000
	// NoticeTitleFallback 是会话没有项目名时的标题兜底文案。
	NoticeTitleFallback = "一轮工作结束"
	// NoticeTitleTurnFailed 是 turn_failed 提醒的固定标题（票 P2-02）。
	NoticeTitleTurnFailed = "一轮工作异常结束"
	// NoticeTitlePermissionPromptSeen 是 permission_prompt_seen 提醒的
	// 固定标题（票 P2-02）。
	NoticeTitlePermissionPromptSeen = "本机有确认在等"
	// NoticeBodyPermissionPromptSeen 是 permission_prompt_seen 提醒的
	// 固定正文：Hermes 只提醒、不代答（ADR-0004）。
	NoticeBodyPermissionPromptSeen = "Hermes 无法代答，请在电脑前处理"
)

// TruncateNoticeBody 把提醒正文按字符（rune）截断到 NoticeBodyMaxChars。
// 纯函数：入参不被改动。
func TruncateNoticeBody(body string) string {
	runes := []rune(body)
	if len(runes) <= NoticeBodyMaxChars {
		return body
	}
	return string(runes[:NoticeBodyMaxChars])
}

// NoticeTitleOf 决定提醒标题：有项目名用项目名，没有用固定文案。
func NoticeTitleOf(projectName string) string {
	if strings.TrimSpace(projectName) == "" {
		return NoticeTitleFallback
	}
	return projectName
}

// BuildTurnFinishedNotice 构造一条 turn_finished 提醒：标题按项目名，
// 正文取最后一条回复并截断到上限（system-design 3.3 其它分支）。纯函数。
func BuildTurnFinishedNotice(id, userID, sessionID, projectName, lastMessage string, now time.Time) Notice {
	return Notice{
		ID:              id,
		UserID:          userID,
		ClaudeSessionID: sessionID,
		Kind:            NoticeKindTurnFinished,
		Title:           NoticeTitleOf(projectName),
		Body:            []byte(TruncateNoticeBody(lastMessage)),
		CreatedAt:       now,
	}
}

// TurnFailedBodyOf 拼一轮异常结束的提醒正文（票 P2-02）：取 error 与
// last_assistant_message 中非空的部分，用空行连接；两者都空时正文为空，
// 由页面按 kind 显示固定文案。纯函数。
func TurnFailedBodyOf(errInfo, lastMessage string) string {
	parts := make([]string, 0, 2)
	if strings.TrimSpace(errInfo) != "" {
		parts = append(parts, errInfo)
	}
	if strings.TrimSpace(lastMessage) != "" {
		parts = append(parts, lastMessage)
	}
	return strings.Join(parts, "\n\n")
}

// BuildTurnFailedNotice 构造一条 turn_failed 提醒：固定标题，正文取报错
// 信息与最后一条回复并截断到上限（票 P2-02）。纯函数。
func BuildTurnFailedNotice(id, userID, sessionID, errInfo, lastMessage string, now time.Time) Notice {
	return Notice{
		ID:              id,
		UserID:          userID,
		ClaudeSessionID: sessionID,
		Kind:            NoticeKindTurnFailed,
		Title:           NoticeTitleTurnFailed,
		Body:            []byte(TruncateNoticeBody(TurnFailedBodyOf(errInfo, lastMessage))),
		CreatedAt:       now,
	}
}

// BuildPermissionPromptSeenNotice 构造一条 permission_prompt_seen 提醒：
// 标题与正文都是固定文案（票 P2-02）。纯函数。
func BuildPermissionPromptSeenNotice(id, userID, sessionID string, now time.Time) Notice {
	return Notice{
		ID:              id,
		UserID:          userID,
		ClaudeSessionID: sessionID,
		Kind:            NoticeKindPermissionPromptSeen,
		Title:           NoticeTitlePermissionPromptSeen,
		Body:            []byte(NoticeBodyPermissionPromptSeen),
		CreatedAt:       now,
	}
}

// NoticeSummary 是提醒的摘要视图（api.md 第 9 节 notice.created 的 payload）：
// 不含加密的正文（services/userfeed 的协作契约——payload 不放加密字段）。
type NoticeSummary struct {
	ID          string  `json:"id"`
	SessionID   string  `json:"session_id"`
	Kind        string  `json:"kind"`
	Title       string  `json:"title"`
	ReadAt      *string `json:"read_at"`
	HoldEndedAt *string `json:"hold_ended_at"`
	CreatedAt   string  `json:"created_at"`
}

// NoticeSummaryOf 从提醒行拼摘要视图。时间是 RFC3339 的 UTC（api.md 第 1 节）。
func NoticeSummaryOf(n Notice) NoticeSummary {
	summary := NoticeSummary{
		ID:        n.ID,
		SessionID: n.ClaudeSessionID,
		Kind:      n.Kind,
		Title:     n.Title,
		CreatedAt: n.CreatedAt.UTC().Format(time.RFC3339),
	}
	if n.ReadAt != nil {
		at := n.ReadAt.UTC().Format(time.RFC3339)
		summary.ReadAt = &at
	}
	if n.HoldEndedAt != nil {
		at := n.HoldEndedAt.UTC().Format(time.RFC3339)
		summary.HoldEndedAt = &at
	}
	return summary
}
