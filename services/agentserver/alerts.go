// 安全提醒（票 24）：代理回 invalid_signature / invalid_approval 错误帧
// 时尽力而为发一条提醒——可能意味着登录态被盗用或代理 Token 被顶替，用
// 户应该立刻知道。未接线（最小装配）时只记日志。
package agentserver

import (
	"context"
	"time"
)

// 代理侧安全错误码封闭词汇（与 agent/signing.go 一致，api.md 同步）。
const (
	ErrInvalidSignatureAgent = "invalid_signature"
	ErrInvalidApprovalAgent  = "invalid_approval"
)

// alertSecurity 发一条安全提醒（尽力而为）：失败只记日志——提醒不能拖
// 垮帧循环，漏一条的代价远小于断通道。签名按帧型给出可读上下文。
func (s *Service) alertSecurity(ctx context.Context, userID string, frame Frame) {
	s.log.Warn("agent signature gate rejected a frame",
		"user_id", userID, "error", frame.Error, "received", frame.Received)
	if s.securityAlerts == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	kind := "signature_gate"
	body := "电脑助手拒绝了一次未通过本机签名验证的" + securityTargetOf(frame.Received) +
		"；如果不是本人在操作，请立即检查登录与设备。"
	if frame.Error == ErrInvalidApprovalAgent {
		body = "电脑助手拒绝了一次未通过本机签名验证的批准操作；如果不是本人在操作，请立即检查登录与设备。"
	}
	if err := s.securityAlerts.CreateSecurityAlert(ctx, userID, kind, body); err != nil {
		s.log.Warn("failed to create security alert notice", "user_id", userID, "err", err)
	}
}

// securityTargetOf 折帧型为面向用户的名词（未知帧型回“远程操作”）。
func securityTargetOf(frameType string) string {
	switch frameType {
	case FrameSessionStart:
		return "新建对话"
	case FrameSessionResume:
		return "续开对话"
	case FrameMessageSend:
		return "发送消息"
	default:
		return "远程操作"
	}
}
