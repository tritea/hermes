package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// ErrHookPayload 表示载荷无法处理：JSON 畸形或缺 session_id（api.md 第 4 节
// “载荷无法处理”）。调用方按 failed 记入口、回 200 空回应。
var ErrHookPayload = errors.New("hook payload unusable")

// hook 载荷只解码 api.md 第 4 节列出的字段，多余字段一律忽略——
// 真实载荷还带 transcript_path、prompt_id、permission_suggestions 等
// （spike FINDINGS），不信任也不存储。解码是纯函数：字节进，结构体出。

// UserPromptSubmitPayload 是本地提交提示词的载荷。prompt 不需要：排队指令
// 的回应只由服务端构造（api.md 第 4 节），原提示词不参与。session_title
// 只在用户自定义了会话标题时出现（票 P2-02），空串表示没有。
type UserPromptSubmitPayload struct {
	SessionID    string
	CWD          string
	AgentID      string
	SessionTitle string
}

// PermissionRequestPayload 是权限、提问与计划审批的载荷（api.md 第 4 节）。
// tool_input 保留原始字节：带答案的回应要把原样放回 updatedInput。
type PermissionRequestPayload struct {
	SessionID      string
	CWD            string
	ToolName       string
	ToolInput      json.RawMessage
	AgentID        string
	PermissionMode string
}

// StopPayload 是一轮工作结束的载荷。background_tasks 与 session_crons 只判
// 空非空（system-design 3.3；spike FINDINGS：Stop 载荷带 session_crons），
// 保留原始字节，元素形态由 Claude Code 自行演化。
type StopPayload struct {
	SessionID            string
	CWD                  string
	LastAssistantMessage string
	StopHookActive       bool
	BackgroundTasks      json.RawMessage
	SessionCrons         json.RawMessage
}

// BackgroundBusy 报告“后台任务未完”（system-design 3.3）：两个任一非空
// 都算在忙。判定交给 HookRawBusy。
func (p StopPayload) BackgroundBusy() bool {
	return HookRawBusy(p.BackgroundTasks) || HookRawBusy(p.SessionCrons)
}

// HookRawBusy 报告一个“任务列表”形态的载荷字段是否非空：缺失、null、
// 空数组与空对象都算空；解析不了的形态按非空处理——后台状态不明的
// 上报按“用户可能在等后台”处理，不发提醒（宁可漏一条提醒，不制造打扰）。
func HookRawBusy(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	var list []json.RawMessage
	if err := json.Unmarshal(trimmed, &list); err == nil {
		return len(list) > 0
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err == nil {
		return len(obj) > 0
	}
	return true
}

// SessionEndPayload 是会话结束的载荷。
type SessionEndPayload struct {
	SessionID string
	Reason    string
}

// StopFailurePayload 是一轮因 API 报错结束的载荷（票 P2-02）：error 与
// last_assistant_message 都可能有也可能没有，提醒正文取其中非空的部分。
type StopFailurePayload struct {
	SessionID            string
	CWD                  string
	Error                string
	LastAssistantMessage string
}

// NotificationPayload 是本机通知类 hook 的载荷（票 P2-02）。只解码分派
// 需要的两个字段；message 等展示性内容不参与处理，不信任也不存储。
type NotificationPayload struct {
	SessionID        string
	NotificationType string
}

type wireUserPromptSubmit struct {
	SessionID    *string `json:"session_id"`
	CWD          string  `json:"cwd"`
	AgentID      string  `json:"agent_id"`
	SessionTitle string  `json:"session_title"`
}

type wirePermissionRequest struct {
	SessionID      *string         `json:"session_id"`
	CWD            string          `json:"cwd"`
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	AgentID        string          `json:"agent_id"`
	PermissionMode string          `json:"permission_mode"`
}

type wireStop struct {
	SessionID            *string         `json:"session_id"`
	CWD                  string          `json:"cwd"`
	LastAssistantMessage string          `json:"last_assistant_message"`
	StopHookActive       bool            `json:"stop_hook_active"`
	BackgroundTasks      json.RawMessage `json:"background_tasks"`
	SessionCrons         json.RawMessage `json:"session_crons"`
}

type wireSessionEnd struct {
	SessionID *string `json:"session_id"`
	Reason    string  `json:"reason"`
}

type wireStopFailure struct {
	SessionID            *string `json:"session_id"`
	CWD                  string  `json:"cwd"`
	Error                string  `json:"error"`
	LastAssistantMessage string  `json:"last_assistant_message"`
}

type wireNotification struct {
	SessionID        *string `json:"session_id"`
	NotificationType string  `json:"notification_type"`
}

// sessionIDOf 取出 session_id：字段缺失或空串都算“缺 session_id”。
func sessionIDOf(id *string) (string, error) {
	if id == nil || *id == "" {
		return "", fmt.Errorf("%w: session_id 缺失", ErrHookPayload)
	}
	return *id, nil
}

// DecodeUserPromptSubmit 解码本地提交提示词的载荷。
func DecodeUserPromptSubmit(raw []byte) (UserPromptSubmitPayload, error) {
	var wire wireUserPromptSubmit
	if err := json.Unmarshal(raw, &wire); err != nil {
		return UserPromptSubmitPayload{}, fmt.Errorf("%w: JSON 无法解析: %v", ErrHookPayload, err)
	}
	sessionID, err := sessionIDOf(wire.SessionID)
	if err != nil {
		return UserPromptSubmitPayload{}, err
	}
	return UserPromptSubmitPayload{
		SessionID:    sessionID,
		CWD:          wire.CWD,
		AgentID:      wire.AgentID,
		SessionTitle: wire.SessionTitle,
	}, nil
}

// DecodePermissionRequest 解码权限请求的载荷。
func DecodePermissionRequest(raw []byte) (PermissionRequestPayload, error) {
	var wire wirePermissionRequest
	if err := json.Unmarshal(raw, &wire); err != nil {
		return PermissionRequestPayload{}, fmt.Errorf("%w: JSON 无法解析: %v", ErrHookPayload, err)
	}
	sessionID, err := sessionIDOf(wire.SessionID)
	if err != nil {
		return PermissionRequestPayload{}, err
	}
	return PermissionRequestPayload{
		SessionID:      sessionID,
		CWD:            wire.CWD,
		ToolName:       wire.ToolName,
		ToolInput:      wire.ToolInput,
		AgentID:        wire.AgentID,
		PermissionMode: wire.PermissionMode,
	}, nil
}

// DecodeStop 解码一轮工作结束的载荷。
func DecodeStop(raw []byte) (StopPayload, error) {
	var wire wireStop
	if err := json.Unmarshal(raw, &wire); err != nil {
		return StopPayload{}, fmt.Errorf("%w: JSON 无法解析: %v", ErrHookPayload, err)
	}
	sessionID, err := sessionIDOf(wire.SessionID)
	if err != nil {
		return StopPayload{}, err
	}
	return StopPayload{
		SessionID:            sessionID,
		CWD:                  wire.CWD,
		LastAssistantMessage: wire.LastAssistantMessage,
		StopHookActive:       wire.StopHookActive,
		BackgroundTasks:      wire.BackgroundTasks,
		SessionCrons:         wire.SessionCrons,
	}, nil
}

// DecodeSessionEnd 解码会话结束的载荷。
func DecodeSessionEnd(raw []byte) (SessionEndPayload, error) {
	var wire wireSessionEnd
	if err := json.Unmarshal(raw, &wire); err != nil {
		return SessionEndPayload{}, fmt.Errorf("%w: JSON 无法解析: %v", ErrHookPayload, err)
	}
	sessionID, err := sessionIDOf(wire.SessionID)
	if err != nil {
		return SessionEndPayload{}, err
	}
	return SessionEndPayload{SessionID: sessionID, Reason: wire.Reason}, nil
}

// DecodeStopFailure 解码一轮因 API 报错结束的载荷（票 P2-02）。
func DecodeStopFailure(raw []byte) (StopFailurePayload, error) {
	var wire wireStopFailure
	if err := json.Unmarshal(raw, &wire); err != nil {
		return StopFailurePayload{}, fmt.Errorf("%w: JSON 无法解析: %v", ErrHookPayload, err)
	}
	sessionID, err := sessionIDOf(wire.SessionID)
	if err != nil {
		return StopFailurePayload{}, err
	}
	return StopFailurePayload{
		SessionID:            sessionID,
		CWD:                  wire.CWD,
		Error:                wire.Error,
		LastAssistantMessage: wire.LastAssistantMessage,
	}, nil
}

// DecodeNotification 解码本机通知类 hook 的载荷（票 P2-02）。
func DecodeNotification(raw []byte) (NotificationPayload, error) {
	var wire wireNotification
	if err := json.Unmarshal(raw, &wire); err != nil {
		return NotificationPayload{}, fmt.Errorf("%w: JSON 无法解析: %v", ErrHookPayload, err)
	}
	sessionID, err := sessionIDOf(wire.SessionID)
	if err != nil {
		return NotificationPayload{}, err
	}
	return NotificationPayload{SessionID: sessionID, NotificationType: wire.NotificationType}, nil
}
