package model

import (
	"encoding/json"
	"fmt"
	"strings"
)

// DecisionInput 是决策请求体（api.md 第 7 节，按请求类型区分的决策集）：
// type 取封闭词汇里的一个值，deny 可带附言与 interrupt，answer 必须带
// answers。客户端只传“选了哪种”，回应由服务端构造（ADR-0004）。
type DecisionInput struct {
	Type      string            `json:"type"`
	Message   *string           `json:"message,omitempty"`
	Interrupt bool              `json:"interrupt,omitempty"`
	Answers   map[string]string `json:"answers,omitempty"`
	// Approval 是 allow 决策的批准证明（票 24，可选）：已配对设备对本机
	// 发出挑战的签名信封。服务器只验形状（ValidateApprovalProof）并原样
	// 透传，验签在代理本机（服务器零密钥零参与）。
	Approval *ApprovalProof `json:"approval,omitempty"`
	// RememberTool 是“本对话内不再询问”（票 28，可选）：只在 permission
	// 请求的 allow 决策上有效，且请求必须属于远程（agent）会话；代理验签
	// 通过后记住该工具，本对话内同工具的黄色/绿色调用不再弹审批。不落库
	// （与 Approval 同一内存透传方式，零迁移）。
	RememberTool bool `json:"remember_tool,omitempty"`
}

// DecodeDecisionInput 解码决策请求体：JSON 进，结构体出；不是合法 JSON
// 返回错误，调用方回 400 validation_failed。
func DecodeDecisionInput(raw []byte) (DecisionInput, error) {
	var in DecisionInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return DecisionInput{}, fmt.Errorf("决策请求体无法解析: %w", err)
	}
	return in, nil
}

// ValidateDecisionForKind 校验一条决策对请求类型合法（api.md 第 7 节的
// 决策表）：类型在封闭词汇里、类型被该 kind 接受、interrupt 只与 deny
// 组合、附言不超过 2000 字符、answers 的键必须是请求里的问题原文且值
// 必须是选项标签。返回字段问题列表，空列表表示合法。
func ValidateDecisionForKind(kind string, in DecisionInput, content []byte) []FieldIssue {
	var issues []FieldIssue
	switch in.Type {
	case DecisionTypeAllow, DecisionTypeDeny, DecisionTypeHandback, DecisionTypeAnswer:
	default:
		issues = append(issues, FieldIssue{Field: "type", Rule: "oneof"})
		return issues
	}
	if !decisionKindAccepts(kind, in.Type) {
		issues = append(issues, FieldIssue{Field: "type", Rule: "kind"})
		return issues
	}
	// 票 28：remember_tool 只属于 permission 请求的 allow 决策；“请求属于
	// 远程会话”这一半在 services/requests 里按上报 Token 用途校验（model
	// 层看不到会话来源）。
	if in.RememberTool && (in.Type != DecisionTypeAllow || kind != RequestKindPermission) {
		issues = append(issues, FieldIssue{Field: "remember_tool", Rule: "permission_allow_only"})
		return issues
	}
	if in.Interrupt && in.Type != DecisionTypeDeny {
		issues = append(issues, FieldIssue{Field: "interrupt", Rule: "deny_only"})
		return issues
	}
	if in.Message != nil && in.Type != DecisionTypeDeny {
		issues = append(issues, FieldIssue{Field: "message", Rule: "deny_only"})
		return issues
	}
	if in.Message != nil && len([]rune(*in.Message)) > DecisionMessageMaxRunes {
		issues = append(issues, FieldIssue{Field: "message", Rule: "max"})
		return issues
	}
	if in.Type == DecisionTypeAnswer {
		issues = append(issues, validateAnswers(in.Answers, content)...)
	}
	return issues
}

// decisionKindAccepts 报告决策类型是否被该请求类型接受（api.md 第 7 节
// 决策表：permission 不收 answer，question 不收 allow，plan 不收 answer）。
func decisionKindAccepts(kind, dtype string) bool {
	switch kind {
	case RequestKindPermission:
		return dtype == DecisionTypeAllow || dtype == DecisionTypeDeny || dtype == DecisionTypeHandback
	case RequestKindQuestion:
		return dtype == DecisionTypeAnswer || dtype == DecisionTypeDeny || dtype == DecisionTypeHandback
	case RequestKindPlan:
		return dtype == DecisionTypeAllow || dtype == DecisionTypeDeny || dtype == DecisionTypeHandback
	default:
		return false
	}
}

// validateAnswers 校验 answers：非空；键必须是请求里的问题原文，值必须是
// 该问题里的选项标签，多选时多个标签用逗号连接，单选必须恰好一个标签
// （api.md 第 7 节）。否则整条决策被拒。
func validateAnswers(answers map[string]string, content []byte) []FieldIssue {
	if len(answers) == 0 {
		return []FieldIssue{{Field: "answers", Rule: "required"}}
	}
	questions, err := ParseQuestionContent(content)
	if err != nil {
		return []FieldIssue{{Field: "answers", Rule: "invalid_content"}}
	}
	var issues []FieldIssue
	for key, value := range answers {
		q, ok := findQuestion(questions, key)
		if !ok {
			issues = append(issues, FieldIssue{Field: "answers", Rule: "unknown_question"})
			return issues
		}
		labels := strings.Split(value, ",")
		for _, label := range labels {
			label = strings.TrimSpace(label)
			if label == "" {
				issues = append(issues, FieldIssue{Field: "answers", Rule: "invalid_option"})
				return issues
			}
			if !optionsHas(q.Options, label) {
				issues = append(issues, FieldIssue{Field: "answers", Rule: "invalid_option"})
				return issues
			}
		}
		if !q.MultiSelect && len(labels) != 1 {
			issues = append(issues, FieldIssue{Field: "answers", Rule: "single_choice"})
			return issues
		}
	}
	return issues
}

// findQuestion 按问题原文找题；找不到返回 false。
func findQuestion(questions []Question, text string) (Question, bool) {
	for _, q := range questions {
		if q.Question == text {
			return q, true
		}
	}
	return Question{}, false
}

// optionsHas 报告标签是否在该题的选项里。
func optionsHas(options []string, label string) bool {
	for _, o := range options {
		if o == label {
			return true
		}
	}
	return false
}

// ApprovalProof 是 allow 决策附带的批准证明（票 24 工具门）：客户端用已
// 配对设备私钥对 "hermes-approve-v1\n…" 签名后的信封。服务器只验形状、
// 原样透传（HTTP 决策体 → 内存 → permission.decision 帧），验签在本机代
// 理侧（服务器零密钥零参与）。
type ApprovalProof struct {
	DeviceID  string `json:"device_id"`
	Nonce     string `json:"nonce"`
	ExpiresAt int64  `json:"expires_at"` // unix 秒，与代理发出挑战时一致
	Sig       string `json:"sig"`
}

// ValidateApprovalProof 只验形状（票 24：服务器不验签）：四个字段齐且
// expires_at 为正数才算完整信封。返回字段问题列表，空列表表示合法。
func ValidateApprovalProof(a *ApprovalProof) []FieldIssue {
	if a == nil {
		return nil
	}
	var issues []FieldIssue
	if a.DeviceID == "" {
		issues = append(issues, FieldIssue{Field: "approval.device_id", Rule: "required"})
	}
	if a.Nonce == "" {
		issues = append(issues, FieldIssue{Field: "approval.nonce", Rule: "required"})
	}
	if a.ExpiresAt <= 0 {
		issues = append(issues, FieldIssue{Field: "approval.expires_at", Rule: "required"})
	}
	if a.Sig == "" {
		issues = append(issues, FieldIssue{Field: "approval.sig", Rule: "required"})
	}
	return issues
}
