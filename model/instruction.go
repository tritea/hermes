package model

import (
	"strings"
	"time"
)

// Instruction 是一条排队给 Claude Code 的指令（system-design 1.2 instructions）。
// Body 在票 15 起按记录加密存储；repository/instruction 负责加解密。
type Instruction struct {
	ID              string `gorm:"column:id;primaryKey;size:36"`
	UserID          string `gorm:"column:user_id;size:36;index;not null"`
	ClaudeSessionID string `gorm:"column:claude_session_id;size:36;index;not null"`
	// Body 是指令正文（加密列）；BodyLen 是明文的字符数（rune），
	// 入库前由服务层按 §6 上限校验，这里如实记录。
	Body       []byte `gorm:"column:body;not null"`
	BodyLen    int    `gorm:"column:body_len;not null;default:0"`
	Status     string `gorm:"column:status;size:16;not null;default:queued;index"`
	CreatedVia string `gorm:"column:created_via;size:16;not null"`
	// 送达时机（ADR-0008）：一轮结束时续做、下次本地提交提示词时附带，
	// 至少选一个；两者都选时先到的断点带走。
	OnStop    bool      `gorm:"column:on_stop;not null"`
	OnPrompt  bool      `gorm:"column:on_prompt;not null"`
	ExpiresAt time.Time `gorm:"column:expires_at;not null"`
	// 送达记录：被哪次入口事件带走（system-design 2.2 的 delivered）。
	DeliveredAt      *time.Time `gorm:"column:delivered_at"`
	DeliveredVia     string     `gorm:"column:delivered_via;size:16;not null;default:''"`
	DeliveredEventID string     `gorm:"column:delivered_event_id;size:36;not null;default:''"`
	CreatedAt        time.Time  `gorm:"column:created_at;not null"`
}

// TableName 指定表名：instructions（system-design 1.2）。
func (Instruction) TableName() string { return "instructions" }

// 指令状态的封闭词汇（system-design 2.2）。
const (
	// InstructionStatusQueued 排队中，等待被事件带走。
	InstructionStatusQueued = "queued"
	// InstructionStatusDelivered 已随某次事件送达。
	InstructionStatusDelivered = "delivered"
	// InstructionStatusCancelled 用户撤销。
	InstructionStatusCancelled = "cancelled"
	// InstructionStatusExpired 会话结束或超过有效期。
	InstructionStatusExpired = "expired"
)

// 指令来源的封闭词汇（system-design 1.2）：网页或 API 客户端。
const (
	InstructionViaWeb = "web"
	InstructionViaAPI = "api"
)

// 指令送达途径的封闭词汇（system-design 1.2）：由哪类事件带走。
const (
	// InstructionDeliveredViaFollowup 追问窗口内直接送达（票 11）。
	InstructionDeliveredViaFollowup = "followup"
	// InstructionDeliveredViaTurnEnd 一轮结束时带指令续做（票 11）。
	InstructionDeliveredViaTurnEnd = "turn_end"
	// InstructionDeliveredViaPromptSubmit 下次本地提交提示词时附带（票 10）。
	InstructionDeliveredViaPromptSubmit = "prompt_submit"
	// InstructionDeliveredViaInbox 经会话收件箱立即送达（票 69）：代理把正文
	// 写进电脑上该会话的收件箱后，服务器直接以已送达建行——它不是事件认领
	// 的途径，AcceptsDelivery 不认它；认领只动 status='queued' 的行，已送达
	// 的行不会再被事件二次带走。
	InstructionDeliveredViaInbox = "inbox"
)

// 指令正文与合并上限（system-design 第 6 节）：正文最多 9000 个字符，
// 连同固定说明合并后不超过 10000。
const (
	InstructionBodyMaxChars     = 9000
	InstructionDeliveryMaxChars = 10000
)

// InstructionDeliveryHead 是服务端加的固定说明（ADR-0004：指令回应由服务端
// 构造，内容是固定说明加用户正文）。长度计入 10000 上限。票 72 起也用于
// 从用户消息正文里剥掉插话固定说明（NormalizeLastPrompt）。
const InstructionDeliveryHead = "用户通过 Hermes 补充了以下指令，请当作用户本人的要求继续执行："

// instructionDeliveryHead 是包内旧名（与导出常量同一值）。
const instructionDeliveryHead = InstructionDeliveryHead

// 合并文本的结构：固定说明换一行接正文，多条之间空一行。
const (
	instructionHeadSeparator = "\n"
	instructionItemSeparator = "\n\n"
)

// ValidateInstructionBody 校验正文的入口规则（system-design 第 6 节），
// 返回问题列表；空列表表示合法。字符按 Unicode 字符数（rune）计。
func ValidateInstructionBody(body string) []FieldIssue {
	var issues []FieldIssue
	if strings.TrimSpace(body) == "" {
		issues = append(issues, FieldIssue{Field: "body", Rule: "required"})
	}
	if len([]rune(body)) > InstructionBodyMaxChars {
		issues = append(issues, FieldIssue{Field: "body", Rule: "max"})
	}
	return issues
}

// FrameInstructionDelivery 把一次带走的排队指令合并成给 Claude 的文本：
// 固定说明在前，正文按送达顺序原样跟随，多条之间空一行。总长不超过
// InstructionDeliveryMaxChars：放不下的留到下次，返回值 taken 是放进去的
// 条数（放不下任何一条时为 0，合并文本为空串——调用方一条也不带走）。
// 纯函数：bodies 不被改动。
func FrameInstructionDelivery(bodies []string) (string, int) {
	framed := instructionDeliveryHead
	taken := 0
	used := len([]rune(framed))
	for i, body := range bodies {
		sep := instructionItemSeparator
		if i == 0 {
			sep = instructionHeadSeparator
		}
		addition := len([]rune(sep)) + len([]rune(body))
		if used+addition > InstructionDeliveryMaxChars {
			break
		}
		framed += sep + body
		used += addition
		taken++
	}
	if taken == 0 {
		return "", 0
	}
	return framed, taken
}

// IsInstructionTerminal 报告指令状态是否终态。queued 之外都是终态，
// 终态不可再变（system-design 2.2）；仓储的转换全部带 status='queued' 条件。
func IsInstructionTerminal(status string) bool {
	return status != InstructionStatusQueued
}

// AcceptsDelivery 报告这条指令是否接受由 via 这类事件带走：一轮结束
// （含追问窗口）看 on_stop，本地提交提示词看 on_prompt。
func (in Instruction) AcceptsDelivery(via string) bool {
	switch via {
	case InstructionDeliveredViaTurnEnd, InstructionDeliveredViaFollowup:
		return in.OnStop
	case InstructionDeliveredViaPromptSubmit:
		return in.OnPrompt
	}
	return false
}

// InstructionView 是指令对象视图（api.md 第 8 节列表形态、第 9 节
// instruction.updated 的载荷）：同一条业务路径拼装，REST 与事件流不漂移。
type InstructionView struct {
	ID           string  `json:"id"`
	Body         string  `json:"body"`
	Status       string  `json:"status"`
	CreatedVia   string  `json:"created_via"`
	OnStop       bool    `json:"on_stop"`
	OnPrompt     bool    `json:"on_prompt"`
	CreatedAt    string  `json:"created_at"`
	DeliveredAt  *string `json:"delivered_at"`
	DeliveredVia string  `json:"delivered_via"`
}

// InstructionViewOf 从指令行拼视图。时间是 RFC3339 的 UTC（api.md 第 1 节）。
func InstructionViewOf(in Instruction) InstructionView {
	view := InstructionView{
		ID:           in.ID,
		Body:         string(in.Body),
		Status:       in.Status,
		CreatedVia:   in.CreatedVia,
		OnStop:       in.OnStop,
		OnPrompt:     in.OnPrompt,
		CreatedAt:    in.CreatedAt.UTC().Format(time.RFC3339),
		DeliveredVia: in.DeliveredVia,
	}
	if in.DeliveredAt != nil {
		at := in.DeliveredAt.UTC().Format(time.RFC3339)
		view.DeliveredAt = &at
	}
	return view
}

// InstructionExpiresAt 按属主设置的有效期算过期时间：非正数按部署默认值
// 兜底，超过上限收紧到 §6 的取值范围（1 到 720 小时，默认 72）。
func InstructionExpiresAt(now time.Time, ttlHours int) time.Time {
	const (
		defaultHours = 72
		maxHours     = 720
	)
	if ttlHours <= 0 {
		ttlHours = defaultHours
	}
	if ttlHours > maxHours {
		ttlHours = maxHours
	}
	return now.Add(time.Duration(ttlHours) * time.Hour)
}
