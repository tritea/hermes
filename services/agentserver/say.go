// say.go 是统一发话（票 73）的服务器侧：POST /agent/conversations/{id}/say。
// 按对话读取模型（ConversationOf）给出的“谁在驱动”选路，只把对应那一份
// 签名信封放进既有帧，另一份丢弃；不改 Interject / SendMessage 的行为，
// 也不新增帧。选路表（唯一事实）：
//
//	web_running   网页行在线在跑        → web_direct  message.send（send_auth）
//	local_waiting 本机行值守挂起中      → queued      instruction.interject（hook_only，interject_auth）
//	local_running 有本机行（电脑在跑）  → inbox/queued instruction.interject（interject_auth，按代理回执定）
//	local_running 没有本机行（窗口推断）→ web_resume  message.send（send_auth）
//	none/未知     有网页行              → web_resume  message.send（send_auth）
//
// agent_id 为空 409 conflict；代理离线 409 agent_offline；指令路径沿用
// Interject 的在途互斥与错误映射（403/409/429/504）。网页路径的代理拒绝仍走
// 既有 agent.message_rejected 事件，不在 HTTP 回应里。
package agentserver

import (
	"context"
	"strings"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// ConversationReader 是统一发话选路依据的读取能力（接口定义在使用方），
// 由 services/sessions.Service 的 ConversationOf 实现（避免包循环）。
type ConversationReader interface {
	ConversationOf(ctx context.Context, userID, rowID string) (*model.ConversationView, error)
}

// SayInput 是统一发话的请求：SessionID 是对话任一成员行 ID；Text 是用户原话；
// Model/Effort 是可选取值（网页路径透传进 message.send）；LocalSessionID 是
// 调用方签 interject_auth 时绑定的本机行 ID（可省略，省略时用解析结果）；
// SendAuth 与 InterjectAuth 是两份独立的签名信封（服务器只验形状，按选路
// 只把对应那一份放进帧）。
type SayInput struct {
	SessionID      string
	Text           string
	Model          string
	Effort         string
	LocalSessionID string
	SendAuth       *CommandAuth
	InterjectAuth  *CommandAuth
}

// SayResult 是统一发话的结果：Route 是 model.SayRoute* 封闭词之一；
// Instruction 只在指令路径（inbox/queued）非空，网页路径为 nil。
type SayResult struct {
	Route       string
	Instruction *model.Instruction
}

// 统一发话特有的 409 conflict 文案（票 73）。
const (
	// sayNoAgentMsg 与前端 chatConversation.noAgent 同一句白话。
	sayNoAgentMsg = "这个目录不在任何远程助手的允许范围内，不能在网页上继续"
	// sayLocalChangedMsg 是 local_session_id 与解析结果不等（两次解析之间
	// 出现更新的本机行）或指令路径缺本机行时的 409。
	sayLocalChangedMsg = "这条对话刚更新过，请重新发送"
	// sayNoWebRowMsg 是网页路径（web_running / none / web_resume）没有网页行
	// 可写时的 409（服务器不给没有签名的消息凭空建行）。
	sayNoWebRowMsg = "这条对话还没有网页这边可以接着跑的记录，请刷新后再试"
)

// Say 是统一发话的主路径：校验正文/模型语法与两份信封信封形状 →
// ConversationOf（404 透传）→ 助手归属与在线预检 → 按 Driver.State 选路。
func (s *Service) Say(ctx context.Context, userID string, in SayInput) (*SayResult, error) {
	trimmed := strings.TrimSpace(in.Text)
	if issues := validateSayText(trimmed); len(issues) > 0 {
		return nil, services.ValidationError(issues)
	}
	choice := TrimModelChoice(ModelChoice{Model: in.Model, Effort: in.Effort})
	if err := ValidateModelSyntax(choice.Model, choice.Effort); err != nil {
		return nil, err
	}
	// 对提供了的每份 auth 都验形状（即使该路线不用那一份）。
	if err := validateCommandAuth(in.SendAuth); err != nil {
		return nil, err
	}
	if err := validateCommandAuth(in.InterjectAuth); err != nil {
		return nil, err
	}
	if s.conversations == nil {
		return nil, internalErr()
	}
	conv, err := s.conversations.ConversationOf(ctx, userID, in.SessionID)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		return nil, internalErr()
	}
	if conv.AgentID == "" {
		return nil, services.NewError(409, model.CodeConflict, sayNoAgentMsg)
	}
	if !conv.Driver.AgentOnline {
		return nil, offlineErr()
	}
	switch conv.Driver.State {
	case model.ConversationDriverWebRunning:
		return s.sayWeb(ctx, userID, conv, trimmed, choice, in.SendAuth, model.SayRouteWebDirect)
	case model.ConversationDriverLocalWaiting:
		return s.sayInstruction(ctx, userID, conv, trimmed, in)
	case model.ConversationDriverLocalRunning:
		if conv.LocalSessionID == "" {
			// 没有本机行（只由 60 秒内 local_window 推断）：按网页续开。
			return s.sayWeb(ctx, userID, conv, trimmed, choice, in.SendAuth, model.SayRouteWebResume)
		}
		return s.sayInstruction(ctx, userID, conv, trimmed, in)
	default:
		// none 与未知状态（防御）一律按网页续开处理。
		return s.sayWeb(ctx, userID, conv, trimmed, choice, in.SendAuth, model.SayRouteWebResume)
	}
}

// validateSayText 校验正文（trim 后 1..MaxMessageChars，与插话同一把尺子）。
func validateSayText(trimmed string) []model.FieldIssue {
	var issues []model.FieldIssue
	runes := []rune(trimmed)
	if len(runes) == 0 {
		issues = append(issues, model.FieldIssue{Field: "text", Rule: "required"})
	}
	if len(runes) > MaxMessageChars {
		issues = append(issues, model.FieldIssue{Field: "text", Rule: "max"})
	}
	return issues
}

// sayWeb 是网页路径（web_direct / web_resume）：要求有网页行，调既有
// SendMessage（帧带 send_auth、Cwd 与可选模型取值；网页路径无在途互斥）。
func (s *Service) sayWeb(ctx context.Context, userID string, conv *model.ConversationView,
	text string, choice ModelChoice, auth *CommandAuth, route string) (*SayResult, error) {
	if conv.WebSessionID == "" {
		return nil, services.NewError(409, model.CodeConflict, sayNoWebRowMsg)
	}
	if err := s.SendMessage(ctx, userID, conv.WebSessionID, text, choice, auth); err != nil {
		return nil, err
	}
	return &SayResult{Route: route}, nil
}

// sayInstruction 是指令路径（local_waiting / local_running 有本机行）：
// local_session_id 绑定校验 → 调既有 Interject（在途互斥、hook_only 判定、
// 往返验签、入队、审计都在里面）→ 按返回指令的 status/delivered_via 定
// route（delivered + inbox → inbox，其余 queued）。
func (s *Service) sayInstruction(ctx context.Context, userID string, conv *model.ConversationView,
	text string, in SayInput) (*SayResult, error) {
	if conv.LocalSessionID == "" {
		return nil, services.NewError(409, model.CodeConflict, sayLocalChangedMsg)
	}
	if in.LocalSessionID != "" && in.LocalSessionID != conv.LocalSessionID {
		return nil, services.NewError(409, model.CodeConflict, sayLocalChangedMsg)
	}
	instruction, err := s.Interject(ctx, userID, InterjectInput{
		SessionID: conv.LocalSessionID,
		AgentID:   conv.AgentID,
		Text:      text,
		Auth:      in.InterjectAuth,
	})
	if err != nil {
		return nil, err
	}
	route := model.SayRouteQueued
	if instruction != nil &&
		instruction.Status == model.InstructionStatusDelivered &&
		instruction.DeliveredVia == model.InstructionDeliveredViaInbox {
		route = model.SayRouteInbox
	}
	return &SayResult{Route: route, Instruction: instruction}, nil
}
