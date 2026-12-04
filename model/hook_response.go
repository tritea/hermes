package model

import (
	"encoding/json"
	"fmt"
)

// HookResponseKind 是回给 Claude Code 的回应形态的封闭词汇（api.md 第 4 节、
// ADR-0004）。回应只能由服务端按请求构造，接口不接受客户端提交回应。
// 票 06 只有空回应；票 07 把带决定的六种形态补进这个集合。
type HookResponseKind string

// 回应形态的封闭词汇（api.md 第 4 节回应表）。
const (
	// HookResponseEmpty 是“不带回决定”的 wire shape for empty
	HookResponseEmpty HookResponseKind = "empty"
	// HookResponseAllow 同意。
	HookResponseAllow HookResponseKind = "allow"
	// HookResponseDeny 拒绝，带附言（附言可为空）。
	HookResponseDeny HookResponseKind = "deny"
	// HookResponseDenyInterrupt 拒绝并停止。
	HookResponseDenyInterrupt HookResponseKind = "deny_interrupt"
	// HookResponseAnswered 提问得到答案：allow 另加 answers。
	HookResponseAnswered HookResponseKind = "answered"
	// HookResponsePlanApproved 计划被同意：allow 带原始 tool_input。
	HookResponsePlanApproved HookResponseKind = "plan_approved"
)

// HookResponse 是一条封闭回应：Kind 取封闭词汇，deny 的附言与带答案
// 回应的 updatedInput 作为载荷。构造只经下面的构造函数与
// BuildResponseForRequest；封闭集合之外的 Kind 编不出来（EncodeHookResponse 拒绝）。
type HookResponse struct {
	Kind         HookResponseKind
	Message      string // deny / deny_interrupt 的附言，可为空
	UpdatedInput []byte // answered / plan_approved 的 updatedInput 原始字节
	Context      string // additional_context 的合并文本（固定说明加指令正文，票 10）
}

// EmptyHookResponse 返回空回应：不等待的路径全部回它。
func EmptyHookResponse() HookResponse {
	return HookResponse{Kind: HookResponseEmpty}
}

// AllowHookResponse 构造同意回应。
func AllowHookResponse() HookResponse {
	return HookResponse{Kind: HookResponseAllow}
}

// DenyHookResponse 构造拒绝回应，附言可为空。
func DenyHookResponse(message string) HookResponse {
	return HookResponse{Kind: HookResponseDeny, Message: message}
}

// DenyInterruptHookResponse 构造拒绝并停止回应。
func DenyInterruptHookResponse(message string) HookResponse {
	return HookResponse{Kind: HookResponseDenyInterrupt, Message: message}
}

// AnsweredHookResponse 构造提问得到答案的回应：updatedInput 是原始
// tool_input 另加 answers 字段（api.md 第 4 节）。
func AnsweredHookResponse(updatedInput []byte) HookResponse {
	return HookResponse{Kind: HookResponseAnswered, UpdatedInput: updatedInput}
}

// PlanApprovedHookResponse 构造计划被同意的回应：updatedInput 是原始
// tool_input（api.md 第 4 节）。
func PlanApprovedHookResponse(updatedInput []byte) HookResponse {
	return HookResponse{Kind: HookResponsePlanApproved, UpdatedInput: updatedInput}
}

// EncodeHookResponse 把回应编码成写回 Claude Code 的 JSON 字节。
// Kind 不在封闭集合里返回错误而不是编出畸形回应；全部六种形态的
// wire 形态只在这里出现（ADR-0004：输出封闭）。
func EncodeHookResponse(r HookResponse) ([]byte, error) {
	switch r.Kind {
	case HookResponseEmpty:
		return []byte("{}"), nil
	case HookResponseAllow, HookResponseAnswered, HookResponsePlanApproved:
		dec := wireDecision{Behavior: "allow"}
		if len(r.UpdatedInput) > 0 {
			dec.UpdatedInput = json.RawMessage(r.UpdatedInput)
		}
		return encodeWithDecision(dec)
	case HookResponseDeny, HookResponseDenyInterrupt:
		dec := wireDecision{Behavior: "deny"}
		if r.Kind == HookResponseDenyInterrupt {
			dec.Interrupt = true
		}
		dec.Message = r.Message
		return encodeWithDecision(dec)
	case HookResponseAdditionalContext:
		return encodeAdditionalContext(r.Context)
	case HookResponseBlock:
		return encodeBlock(r.Context)
	default:
		return nil, fmt.Errorf("hook response kind %q 不在封闭集合里", string(r.Kind))
	}
}

// wireDecision 是 decision 对象的字段序固定的 wire 形态：结构体字段
// 按声明序输出，保证编出来的 JSON 逐字匹配 api.md 第 4 节。
type wireDecision struct {
	Behavior     string          `json:"behavior"`
	Interrupt    bool            `json:"interrupt,omitempty"`
	Message      string          `json:"message,omitempty"`
	UpdatedInput json.RawMessage `json:"updatedInput,omitempty"`
}

// encodeWithDecision 包上 hookSpecificOutput 外壳。
func encodeWithDecision(dec wireDecision) ([]byte, error) {
	body := struct {
		HookSpecificOutput struct {
			HookEventName string       `json:"hookEventName"`
			Decision      wireDecision `json:"decision"`
		} `json:"hookSpecificOutput"`
	}{}
	body.HookSpecificOutput.HookEventName = HookEventPermissionRequest
	body.HookSpecificOutput.Decision = dec
	out, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("failed to encode hook response: %w", err)
	}
	return out, nil
}

// BuildResponseForRequest 按终态构造回应（system-design 2.1 的回应表）。
// pending 编不出回应：调用方只在终态调用它。
func BuildResponseForRequest(req Request) (HookResponse, error) {
	switch req.Status {
	case RequestStatusApproved:
		return AllowHookResponse(), nil
	case RequestStatusDenied:
		return DenyHookResponse(decisionMessageOf(req)), nil
	case RequestStatusDeniedInterrupt:
		return DenyInterruptHookResponse(decisionMessageOf(req)), nil
	case RequestStatusDeniedTimeout:
		return DenyHookResponse(decisionMessageOf(req)), nil
	case RequestStatusAnswered:
		return AnsweredHookResponse(mergeAnswers(req.Content, req.Answers)), nil
	case RequestStatusHandedBack, RequestStatusExpired, RequestStatusClientGone, RequestStatusAbandoned:
		return EmptyHookResponse(), nil
	default:
		return HookResponse{}, fmt.Errorf("请求 %s 状态 %q 编不出回应", req.ID, req.Status)
	}
}

// decisionMessageOf 取决策附言：decision_message 字节解成字符串。
func decisionMessageOf(req Request) string {
	if len(req.DecisionMessage) == 0 {
		return ""
	}
	return string(req.DecisionMessage)
}

// HookResponseAdditionalContext 附带指令：提交提示词时把排队指令作为
// additionalContext 带上（api.md 第 4 节）。它不在 ADR-0004 的决策词汇里，
// 但同样是服务端按请求构造的封闭形态，所以编进同一个编码函数。
const HookResponseAdditionalContext HookResponseKind = "additional_context"

// AdditionalContextHookResponse 构造附带指令回应：context 是服务端加的
// 固定说明加指令正文（票 10）。
func AdditionalContextHookResponse(context string) HookResponse {
	return HookResponse{Kind: HookResponseAdditionalContext, Context: context}
}

// HookResponseBlock 带指令续做（api.md 第 4 节回应表“带指令续做”，票 11）：
// 工作结束时阻止结束，reason 是服务端加的固定说明加指令正文。同样不在
// ADR-0004 的决策词汇里，编进同一个编码函数。
const HookResponseBlock HookResponseKind = "block"

// BlockHookResponse 构造带指令续做回应：reason 是固定说明加指令正文。
func BlockHookResponse(reason string) HookResponse {
	return HookResponse{Kind: HookResponseBlock, Context: reason}
}

// wireAdditionalContext 是附带指令回应的字段序固定的 wire 形态
// （spike FINDINGS S6 实测生效的形态）。
type wireAdditionalContext struct {
	HookSpecificOutput struct {
		HookEventName     string `json:"hookEventName"`
		AdditionalContext string `json:"additionalContext"`
	} `json:"hookSpecificOutput"`
}

// encodeAdditionalContext 编出附带指令回应。
func encodeAdditionalContext(context string) ([]byte, error) {
	var body wireAdditionalContext
	body.HookSpecificOutput.HookEventName = HookEventUserPromptSubmit
	body.HookSpecificOutput.AdditionalContext = context
	out, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("failed to encode hook response: %w", err)
	}
	return out, nil
}

// wireBlock 是带指令续做回应的字段序固定的 wire 形态（api.md 第 4 节：
// 顶层 decision/reason，不带 hookSpecificOutput 外壳）。
type wireBlock struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

// encodeBlock 编出带指令续做回应。
func encodeBlock(reason string) ([]byte, error) {
	out, err := json.Marshal(wireBlock{Decision: "block", Reason: reason})
	if err != nil {
		return nil, fmt.Errorf("failed to encode hook response: %w", err)
	}
	return out, nil
}
