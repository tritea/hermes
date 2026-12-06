package model

import "time"

// HookEvent 是一次 hook 上报的入口记录（system-design 1.2 hook_events）。
// 只存元数据：事件名、处理结果、HTTP 状态、延迟与请求 ID，不含载荷内容。
// 只追加，不更新（repository/hookevent）。
type HookEvent struct {
	ID              string    `gorm:"column:id;primaryKey;size:36"`
	UserID          string    `gorm:"column:user_id;size:36;index;not null"`
	APITokenID      string    `gorm:"column:api_token_id;size:36;index;not null"`
	ClaudeSessionID string    `gorm:"column:claude_session_id;size:36;not null;default:''"`
	Event           string    `gorm:"column:event;size:64;not null"`
	Outcome         string    `gorm:"column:outcome;size:16;not null;index"`
	HTTPStatus      int       `gorm:"column:http_status;not null;default:0"`
	LatencyMs       int       `gorm:"column:latency_ms;not null;default:0"`
	RequestID       string    `gorm:"column:request_id;size:36;not null;default:''"`
	CreatedAt       time.Time `gorm:"column:created_at;not null"`
}

// TableName 指定表名：hook_events（system-design 1.2），不采用 GORM 的复数推断。
func (HookEvent) TableName() string { return "hook_events" }

// Hook 事件的封闭词汇：名称沿用 Claude Code 自己的叫法（GLOSSARY），
// 路径键是它们在生成配置里的 kebab-case 形态（api.md 第 4 节）。
// StopFailure 与 Notification 是票 P2-02 的两个附加提醒事件：只提醒、
// 不决策（ADR-0004），不在 Token 的 event_policy 封闭键里。
const (
	HookEventUserPromptSubmit  = "UserPromptSubmit"
	HookEventPermissionRequest = "PermissionRequest"
	HookEventStop              = "Stop"
	HookEventSessionEnd        = "SessionEnd"
	HookEventStopFailure       = "StopFailure"
	HookEventNotification      = "Notification"
)

// 路径键：POST /api/v1/hooks/{event} 的 {event} 段（api.md 第 4 节）。
const (
	HookPathUserPromptSubmit  = "user-prompt-submit"
	HookPathPermissionRequest = "permission-request"
	HookPathStop              = "stop"
	HookPathSessionEnd        = "session-end"
	HookPathStopFailure       = "stop-failure"
	HookPathNotification      = "notification"
)

// NotificationTypePermissionPrompt 是 Notification 载荷里我们处理的唯一
// 通知类型：本机出现了不触发 PermissionRequest 的确认弹窗。其余类型
// （idle_prompt 等）按未知事件回空丢回本机（票 P2-02）。
const NotificationTypePermissionPrompt = "permission_prompt"

// HookOutcome 是入口记录的处理结果的封闭词汇（system-design 1.2）。
// 本票只写 passed、unhandled、failed；held/shed/rejected 随票 07、
// 票 10、票 11 的流程接入。
const (
	// HookOutcomeReceived 入口记录已落库、处理尚未结束（ADR-0009）：值守
	// 挂起期间时间线立刻能看到这条 Stop，结束时由 finalize 改成 held/passed。
	HookOutcomeReceived = "received"
	// HookOutcomeHeld 回应被挂起等待远程决策（票 07）。
	HookOutcomeHeld = "held"
	// HookOutcomePassed 立即放行：记录本地活动或登记会话后回空回应。
	HookOutcomePassed = "passed"
	// HookOutcomeRejected 决策到达但不再接受（票 07）。
	HookOutcomeRejected = "rejected"
	// HookOutcomeUnhandled 不在处理清单里的事件：只回空回应，不登记会话。
	HookOutcomeUnhandled = "unhandled"
	// HookOutcomeShed 超出挂起上限，不创建请求（票 07）。
	HookOutcomeShed = "shed"
	// HookOutcomeFailed 载荷无法处理：畸形 JSON 或缺 session_id。
	HookOutcomeFailed = "failed"
)

// hookEventPaths 是事件名到路径键的映射。SessionStart 在 2.1.91 不支持
// http hook（spike FINDINGS S2），不在表里：路径不认识的都按未处理事件接受。
var hookEventPaths = map[string]string{
	HookEventUserPromptSubmit:  HookPathUserPromptSubmit,
	HookEventPermissionRequest: HookPathPermissionRequest,
	HookEventStop:              HookPathStop,
	HookEventSessionEnd:        HookPathSessionEnd,
	HookEventStopFailure:       HookPathStopFailure,
	HookEventNotification:      HookPathNotification,
}

// HookEventFromPath 把 URL 的 {event} 段翻译成 Claude Code 的事件名；
// 不是路径键之一时第二个返回值为 false（调用方按未处理事件接受它，
// 入口记录里的事件名就写路径段本身）。
func HookEventFromPath(path string) (string, bool) {
	for event, key := range hookEventPaths {
		if key == path {
			return event, true
		}
	}
	return "", false
}

// IsReminderHookEvent 报告一个事件是否是附加提醒事件（票 P2-02 的
// stop-failure 与 notification）：只提醒、不决策（ADR-0004），不在 Token
// 的 event_policy 封闭键集合里——接不接入由生成的 hook 配置决定（页面
// 勾选后才写进本机设置），本机发来了服务端就处理，不做接入策略过滤。
func IsReminderHookEvent(event string) bool {
	switch event {
	case HookEventStopFailure, HookEventNotification:
		return true
	}
	return false
}
