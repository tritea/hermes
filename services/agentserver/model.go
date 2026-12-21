// 对话可选模型与推理强度的帧词汇与语法（票 58，spec 决策 66）。
//
// 清单由远程助手上报（whitelist.announce 的增字段），服务器与网页都改不了；
// 取值是 --model / --effort 的原样值（档位别名 haiku/sonnet/opus 或自定义
// 模型全名；保留值 default = 不带 --model）。服务器只做语法与“在当前上报
// 清单内”的预检——权威判定在代理本机（与允许的文件夹同一权威模型）。
//
// 本文件是两侧（代理与服务器）的单一事实源：帧名、保留值、长度上限、
// 超时常量与语法校验都在这里；代理侧新增的清单/标签解析在 agent/models.go。
package agentserver

import (
	"regexp"
	"strings"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// 票 58 的封闭词汇与常量（只增不改）。
const (
	// FrameSessionSetModel 是服务器→代理的切换指令（只回应答，不主动发）。
	FrameSessionSetModel = "session.set_model"
	// FrameSessionModelResult 是代理→服务器对 session.set_model 的回应；只
	// 在收到 set_model 时出现（老代理回 unknown_frame，老服务器不会请求）。
	FrameSessionModelResult = "session.model_result"
	// FrameInstructionInterject 是服务器→代理的插话（票 67，ADR-0018）：代
	// 理只过入口门与验签、回 instruction.result，不起进程、不找会话；服务
	// 器收到应答后才把指令入队。
	FrameInstructionInterject = "instruction.interject"
	// FrameInstructionResult 是代理→服务器对 instruction.interject 的回应。
	FrameInstructionResult = "instruction.result"
	// ModelDefault 是保留 id：不带 --model（用那台电脑的 Claude Code 默认）。
	ModelDefault = "default"
	// MaxModelIDBytes 是模型取值的长度上限（字节）。
	MaxModelIDBytes = 128
	// DefaultModelSwitchTimeout 是服务器等待 session.model_result 的上限。
	DefaultModelSwitchTimeout = 10 * time.Second
	// AgentRejectModelNotAllowed 是代理拒绝词汇里新增的唯一一键：取值不在
	// 本机清单里（含清单显式关闭“默认”时的 default）。
	AgentRejectModelNotAllowed = "model_not_allowed"
	// InterjectDeliveredViaInbox 是 instruction.result 里"已写进收件箱"的
	// 唯一非空取值（票 69）：服务器按它直接建已送达的指令；其他非空值按空
	// 处理（照票 67 排队）并记 Warn。与 model.InstructionDeliveredViaInbox
	// 同值——帧词汇与指令列词汇各归各的文件，两侧对拍用例钉住。
	InterjectDeliveredViaInbox = "inbox"
)

// InterjectFallbackReasons 是 instruction.result 里 fallback_reason 的封闭
// 词汇（票 69，只增不改）：服务器只把它原样记进日志与审计 Meta，不校验、
// 不解释语义——网页按指令的 status/delivered_via 渲染气泡，退回就是票 67
// 的"排队中"。不含地址、令牌、错误原文。
var InterjectFallbackReasons = []string{
	"hook_only",      // 服务器要求只走 hook 通道（本机行值守挂起中）
	"no_inbox",       // 这台电脑上没有该会话的收件箱条目（含文件损坏/被删）
	"folder",         // 条目的 cwd 不在本代理允许的文件夹
	"owned",          // 本代理对该会话键有存活进程（单写者，票 64 决策 73）
	"connect_failed", // 连接收件箱管道失败
	"write_failed",   // 写接收件箱失败
	"timeout",        // 投递等待超时（总预算 3 秒内没写完）
	"internal",       // 本机内部错误
}

// EffortLevels 是推理强度的封闭词汇（顺序即展示顺序）。
var EffortLevels = []string{"low", "medium", "high", "max"}

// OfferedModel 是清单里的一项（线上形态，键名 id/label）。
type OfferedModel struct {
	// ID 是 --model 的原样值；default = 不带参数。
	ID string `json:"id"`
	// Label 是展示名（真实模型名或自定义 label）；标签错了不影响行为。
	Label string `json:"label"`
}

// ModelChoice 是一次模型/推理强度取值（HTTP 请求与内部调用共用）。
// 空串表示“没指定”：帧里缺省时由代理的 models.default / default_effort
// 兜底；default 明确表示不带 --model。
type ModelChoice struct {
	Model  string
	Effort string
}

// IsZero 报告两项都没指定。
func (c ModelChoice) IsZero() bool { return c.Model == "" && c.Effort == "" }

// modelIDPattern 是模型取值的字符集：字母数字开头，只含 A-Z a-z 0-9 . _ : @
// [ ] -，总长由 MaxModelIDBytes 约束（正则本身按 128 字节封顶）。
var modelIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@\[\]-]{0,127}$`)

// tierNamePattern 是 Claude Code 档位别名的语法（agent.yaml 的 tiers 项）。
var tierNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// IsValidModelID 报告模型取值是否符合语法（空串不在这里判定）。
func IsValidModelID(model string) bool {
	if model == "" || len(model) > MaxModelIDBytes {
		return false
	}
	return modelIDPattern.MatchString(model)
}

// IsValidTierName 报告档位别名是否符合语法（agent.yaml 的 tiers 项）。
func IsValidTierName(name string) bool {
	return tierNamePattern.MatchString(name)
}

// IsValidEffort 报告推理强度是否在封闭词汇内（空串表示不指定，返回 true）。
func IsValidEffort(effort string) bool {
	if effort == "" {
		return true
	}
	for _, level := range EffortLevels {
		if effort == level {
			return true
		}
	}
	return false
}

// IsEffortLevel 报告推理强度是否恰在四档词汇内（不含空串）。
func IsEffortLevel(effort string) bool {
	return effort != "" && IsValidEffort(effort)
}

// ValidateModelSyntax 校验一次请求里的 model/effort 语法（票 58）：model 为空
// （缺省）或合法 id（含保留值 default），effort 为空或四档之一。失败回
// 400 validation_failed（服务器预检是便利，权威在代理）。
func ValidateModelSyntax(modelID, effort string) error {
	var issues []model.FieldIssue
	if modelID != "" && !IsValidModelID(modelID) {
		issues = append(issues, model.FieldIssue{Field: "model", Rule: "model_id"})
	}
	if !IsValidEffort(effort) {
		issues = append(issues, model.FieldIssue{Field: "effort", Rule: "oneof"})
	}
	if len(issues) > 0 {
		return services.ValidationError(issues)
	}
	return nil
}

// containsOfferedModel 报告清单里是否有该 id。
func containsOfferedModel(models []OfferedModel, id string) bool {
	for _, m := range models {
		if m.ID == id {
			return true
		}
	}
	return false
}

// containsString 报告切片里是否有该值。
func containsString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

// CheckModelChoice 按当前上报的清单预检一次取值（票 58）：两项都空放行；
// model 必须在 models 清单里、effort 必须在 efforts 里。清单为空（老代理
// 没上报）时提示更新远程助手；否则按“这台电脑上不能用”的 409 conflict。
// 权威判定仍在代理本机——这里只把注定被拒的请求提前说清。
func CheckModelChoice(ann AnnouncedWhitelist, choice ModelChoice) error {
	if choice.IsZero() {
		return nil
	}
	if choice.Model != "" && !containsOfferedModel(ann.Models, choice.Model) {
		if len(ann.Models) == 0 {
			return services.NewError(409, model.CodeConflict, "这台电脑上的远程助手版本太旧，请先更新后再选模型")
		}
		return services.NewError(409, model.CodeConflict, "这台电脑上不能用这个模型或推理强度，请换一个")
	}
	if choice.Effort != "" && !containsString(ann.Efforts, choice.Effort) {
		if len(ann.Efforts) == 0 {
			return services.NewError(409, model.CodeConflict, "这台电脑上的远程助手版本太旧，请先更新后再选推理强度")
		}
		return services.NewError(409, model.CodeConflict, "这台电脑上不能用这个模型或推理强度，请换一个")
	}
	return nil
}

// commandRejectError 把代理错误帧的码映射成 HTTP 错误（票 67 从
// ModelChoiceError 抽出，供切换模型与插话的应答路径共用）：文案里提到
// 动作的地方按 action 填（“切换模型”/“插话”）。用原样码，不归一成
// internal——unknown_frame 必须映射成“请先更新”。
func commandRejectErrorWith(code, action string) error {
	switch code {
	case "unknown_frame":
		return services.NewError(409, model.CodeConflict, "请先更新这台电脑上的远程助手，再"+action)
	case AgentRejectPairingRequired, AgentRejectInvalidSignature:
		return services.NewError(403, model.CodeForbidden, "没有通过电脑的验证，请重新配对后再试")
	case AgentRejectAgentPaused:
		return services.NewError(409, model.CodeConflict, "远程助手已暂停，暂时不能"+action)
	case AgentRejectModeOff:
		return services.NewError(409, model.CodeConflict, "远程助手已关闭远程指令，暂时不能"+action)
	case AgentRejectRateLimited:
		return services.NewError(429, model.CodeRateLimited, "操作太频繁，请稍后再试")
	case "agent_offline":
		return services.NewError(409, model.CodeAgentOffline, "远程助手当前不在线，请稍后再试")
	default:
		return services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
}

// commandRejectError 是切换模型档的文案（票 58 的映射不变）。
func commandRejectError(code string) error {
	return commandRejectErrorWith(code, "切换模型")
}

// ModelChoiceError 是代理侧拒绝词汇到 HTTP 错误的统一映射（票 58，
// session.set_model 的应答路径）：
//
//	model_not_allowed              409 conflict 白话
//	unknown_frame                  409 conflict 请先更新远程助手
//	pairing_required/invalid_signature 403 forbidden 重新配对
//	agent_paused/mode_off/rate_limited 沿用既有白话（409/429）
//	agent_offline（本地等待表注入）      409 agent_offline
func ModelChoiceError(code string) error {
	if code == AgentRejectModelNotAllowed {
		return services.NewError(409, model.CodeConflict, "这台电脑上不能用这个模型或推理强度，请换一个")
	}
	if code == AgentRejectSessionLimit {
		return services.NewError(409, model.CodeConflict, "远程助手的会话数已满，请稍后再试")
	}
	if code == "spawn_failed" {
		return services.NewError(500, model.CodeInternal, "电脑上的助手没能启动这个对话，请稍后再试")
	}
	return commandRejectError(code)
}

// InterjectRejectError 是插话应答路径的同一映射（票 67）：动作文案换成
// “插话”；model_not_allowed/session_limit/spawn_failed 不会出现在
// instruction.interject 的应答里（代理不起进程、不解析清单），按 internal
// 兜底。
func InterjectRejectError(code string) error {
	switch code {
	case AgentRejectModelNotAllowed, AgentRejectSessionLimit, "spawn_failed":
		return services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
	return commandRejectErrorWith(code, "插话")
}

// TrimModelChoice 规范化一次取值（只做首尾空白清理，不做小写化——模型全名
// 可能大小写敏感）。空串保持空串。
func TrimModelChoice(choice ModelChoice) ModelChoice {
	return ModelChoice{Model: strings.TrimSpace(choice.Model), Effort: strings.TrimSpace(choice.Effort)}
}
