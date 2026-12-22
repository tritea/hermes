// conversation.go：对话的读取模型（票 68，spec 决策 77、ADR-0017 第 1 条）。
// 存储仍是两类会话行（网页行与本机行各自的状态机），归并在读取层完成：
// 一条对话由网页行（0/1，规范行优先）、本机行（0/1）与只存在于电脑上的
// 扫描记录（0/1）组成。本文件只有纯数据结构与状态词常量；归并逻辑在
// services/sessions 与 services/agentserver。
package model

import (
	"strings"
	"time"
)

// 对话的“谁在驱动”状态词（封闭词汇，api.md 第 8 节，票 68）：
// local_running 电脑上的窗口在跑（等你确认也算）；local_waiting 值守挂起
// 等你回话；web_running 网页这边有存活进程在跑；none 都没在跑。前端按
// 这一组字面量判定状态词与输入框形态，不得改名。
const (
	ConversationDriverLocalRunning = "local_running"
	ConversationDriverLocalWaiting = "local_waiting"
	ConversationDriverWebRunning   = "web_running"
	ConversationDriverNone         = "none"
)

// DriverView 是对话的“谁在驱动”块（列表条目与详情 conversation 块共用）：
// State 是上面的封闭词汇；AgentOnline 是该对话所属远程助手当前是否在线
// （没有网页行时为 false）；UpdatedAt 是本机行、网页行最近事件时间与最近
// 一条本机窗口消息时间三者的最大值，全都没有时为空。
type DriverView struct {
	State       string
	AgentOnline bool
	UpdatedAt   *time.Time
}

// ConversationView 是一条对话的读取模型（票 68）：列表条目（GET
// /agent/conversations）与详情 conversation 块（GET /sessions/{id}）共用，
// 由 services/sessions 在读视图层拼装，库里没有对应表。规范行优先取网页行
// （只读跟随行或接管后的代理行），没有网页行时取本机行；ID、state、
// pending_requests 等规范行字段取规范行的值。子代理行（agent_id 非空）
// 是独立对话，不与主会话归并。
type ConversationView struct {
	ID          string
	SessionKey  string
	CWD         string
	ProjectName string
	Title       string
	DisplayName string
	// LastPrompt 是该对话网页行下最近一条用户文本消息的正文（票 72），经
	// NormalizeLastPrompt 规范化：空白折叠、剥掉插话固定说明、超长截到
	// 120 字符加“…”。没有网页行或没有用户消息时为空串。
	LastPrompt      string
	ShortKey        string
	SubAgent        bool
	ViewOnly        bool
	State           string
	PendingRequests int64
	Driver          DriverView
	CreatedAt       time.Time
	// WebSessionID 是成员里的网页行（只读跟随行或代理行）ID；没有为空串。
	WebSessionID string
	// LocalSessionID 是成员里的本机行（hooks 用途、agent_id 为空）ID；没有为空串。
	LocalSessionID string
	// RowIDs 是成员行 ID 集合（网页行在前、本机行在后）：详情把成员行 ID
	// 交给页面，页面按集合匹配事件与审批卡（事件流不改写）。
	RowIDs []string
	// AgentID 是对话所属远程助手的 public_id（详情 conversation 块的
	// agent_id）：有网页行取网页行的接入码；没有网页行时按目录被哪台助手
	// 的允许文件夹覆盖来定（多个都覆盖取 Token 清单里第一个）；没有任何
	// 助手覆盖时为空串，传输层输出 null。
	AgentID string
}

// LastPromptMaxRunes 是 last_prompt 的截断上限（票 72，与 agent/resumable.go
// 的 resumableSummaryLimit 同口径：按 rune 计，超出加“…”）。
const LastPromptMaxRunes = 120

// NormalizeLastPrompt 把最近一条用户消息原文规范化成对话名用的 last_prompt
// （票 72，纯函数）：去首尾空白、换行与连续空白收成单个空格；若以插话
// 送达的固定说明开头（model.InstructionDeliveryHead）去掉前缀与紧随的
// 换行只留用户原话；超过 LastPromptMaxRunes 个 rune 截断加“…”；空正文
// 返回空串（视为没有这条，调用方按空串处理）。英文对应句当前仓库没有
// 产出方（services/instructions、services/turns 与前端都只有中文固定说明）。
func NormalizeLastPrompt(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, instructionDeliveryHead) {
		s = strings.TrimSpace(s[len(instructionDeliveryHead):])
	}
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) > LastPromptMaxRunes {
		return string(runes[:LastPromptMaxRunes]) + "…"
	}
	return s
}
