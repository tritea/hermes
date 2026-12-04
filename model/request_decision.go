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
