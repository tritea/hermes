// 代理侧拒绝的可见化（票 27）：代理对 session.start / session.resume /
// message.send 的拒绝原先只回错误帧、服务器只记日志——网页看不到任何反馈。
// 本文件把错误帧按帧型翻译成用户可见的结果：被拒的会话行收敛 ended，并
// 经既有用户事件流（与 agent.message 同一模式：落 user_events + 总线唤醒）
// 发布 agent.session_rejected / agent.message_rejected。事件载荷只带
// {claude_session_id, code}，面向用户的文案在前端 i18n 里按 code 取。
package agentserver

import (
	"context"
	"errors"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/realtime"
)

// 代理拒绝的错误码封闭词汇（票 27，只增不改）：与 agent 侧的错误帧一致。
// 服务器只透传 code；未知码归入 internal（前端有兜底文案）。
const (
	AgentRejectPairingRequired      = "pairing_required"
	AgentRejectInvalidSignature     = "invalid_signature"
	AgentRejectInvalidApproval      = "invalid_approval"
	AgentRejectAgentPaused          = "agent_paused"
	AgentRejectModeOff              = "mode_off"
	AgentRejectRateLimited          = "rate_limited"
	AgentRejectSessionLimit         = "session_limit"
	AgentRejectFolderNotAllowed     = "folder_not_allowed"
	AgentRejectSessionActiveLocally = "session_active_locally"
	AgentRejectUnknownSession       = "unknown_session"
	AgentRejectSpawnFailed          = "spawn_failed"
	AgentRejectInternal             = "internal"
	// AgentRejectModelNotAllowed 在 model.go（票 58，与帧常量同处单一事实源）。
)

// agentRejectCodes 是上述词汇的判定表（封闭集合）。
var agentRejectCodes = map[string]bool{
	AgentRejectPairingRequired:      true,
	AgentRejectInvalidSignature:     true,
	AgentRejectInvalidApproval:      true,
	AgentRejectAgentPaused:          true,
	AgentRejectModeOff:              true,
	AgentRejectRateLimited:          true,
	AgentRejectSessionLimit:         true,
	AgentRejectFolderNotAllowed:     true,
	AgentRejectSessionActiveLocally: true,
	AgentRejectUnknownSession:       true,
	AgentRejectSpawnFailed:          true,
	AgentRejectInternal:             true,
	AgentRejectModelNotAllowed:      true,
}

// normalizeAgentRejectCode 把代理上报的错误码收敛到封闭词汇：词汇外的码
// （send_failed/unknown_frame/invalid_frame 等）按 internal 处理——用户至少
// 能看到“电脑上出了点问题”，而不是继续假等。
func normalizeAgentRejectCode(code string) string {
	if agentRejectCodes[code] {
		return code
	}
	return AgentRejectInternal
}

// handleAgentError 处理代理的 error 帧（票 27）：按 Received 帧型把拒绝
// 变成可见结果。返回给代理的回应恒为 nil——错误帧回错误帧会造成乒乓。
//
// 只处理有“可见结果对象”的两类：
//   - session.start / session.resume：会话行收敛 ended + agent.session_rejected
//   - message.send：agent.message_rejected（不落消息行、不改会话状态）
//
// stop/interrupt/permission.decision 的拒绝没有可展示的回显对象：安全操作
// 本身即时生效，签名失败另有安全提醒（票 24）。
func (s *Service) handleAgentError(ctx context.Context, tok model.APIToken, frame Frame) {
	code := normalizeAgentRejectCode(frame.Error)
	switch frame.Received {
	case FrameSessionStart, FrameSessionResume:
		s.handleSessionRejected(ctx, tok, frame, code)
	case FrameMessageSend:
		s.publishAgentReject(ctx, tok.UserID, model.UserEventAgentMessageRejected, frame.SessionRowID, code)
	case FrameSessionSetModel:
		// 票 58：切换的拒绝投递给等待中的 HTTP 请求（不发用户事件——切换
		// 没有”未送达的回显”可改；HTTP 回应就是可见结果）。用原样码：老代理
		// 的 unknown_frame 必须映射成”请先更新”，不能归一成 internal。
		s.failModelSwitch(tok.ID, frame.SessionRowID, frame.Error)
	case FrameInstructionInterject:
		// 票 67：插话的拒绝同样投递给等待中的 HTTP 请求（入口门/验签的拒绝
		// 与超时都不入队、不写服务器审计——审计在通过后才有）。用原样码，
		// 理由同上。
		s.failInterject(tok.ID, frame.SessionRowID, frame.Error)
	default:
		// 其余帧型没有可见结果对象：保留既有日志语义。
	}
}

// handleSessionRejected 把一次被拒的建会话/续开落成可见结果：行仍是
// running 时标 ended（记 ended_at），随后发 agent.session_rejected。行已
// 结束（重复拒绝/竞争路径已收尾）时不重复发事件。
func (s *Service) handleSessionRejected(ctx context.Context, tok model.APIToken, frame Frame, code string) {
	if frame.SessionRowID == "" {
		return
	}
	if s.sessions != nil {
		row, err := s.sessions.GetOwnedSession(ctx, tok.UserID, frame.SessionRowID)
		if err != nil {
			if !errors.Is(err, model.ErrNotFound) {
				s.log.Warn("failed to load rejected agent session",
					"token_id", tok.ID, "row_id", frame.SessionRowID, "err", err)
			}
			return // 行不存在/不属该属主：没有可展示的对象
		}
		// 票 65 审查：只读跟随行建行即 ended（接管被 60 秒守卫拒绝时也回
		// session_active_locally），也要让页面看到原因，但不改行状态。
		if row.ViewOnly {
			s.publishAgentReject(ctx, tok.UserID, model.UserEventAgentSessionRejected, frame.SessionRowID, code)
			return
		}
		if row.State != model.ClaudeSessionStateRunning {
			return // 已不是 running：不重复收敛，也不重复提示
		}
		if s.states != nil {
			at := s.clock.Now()
			if err := s.states.UpdateAgentSessionState(ctx, tok.UserID, row.ID, "", model.ClaudeSessionStateEnded, &at); err != nil {
				// 标 ended 失败仍发事件：用户至少知道被拒了，行状态由下一次
				// 重连对账兜底。
				s.log.Warn("failed to mark rejected agent session ended",
					"token_id", tok.ID, "row_id", row.ID, "err", err)
			}
		}
	}
	s.publishAgentReject(ctx, tok.UserID, model.UserEventAgentSessionRejected, frame.SessionRowID, code)
}

// publishUserEvent 是用户事件的统一出口（票 35 从 publishAgentReject 抽
// 出）：先落 user_events（长轮询按游标权威读取），再经进程内总线唤醒等
// 待中的长轮询。feed 缺省（最小装配）时只发总线信号；refID 为空是调用方
// 错误，直接跳过。追加失败只记日志：权威状态已由调用方先写库，事件断一
// 条由下一次轮次信号兜底，不回滚、不报错。
func (s *Service) publishUserEvent(ctx context.Context, userID string, typ model.UserEventType, refID string, payload map[string]any) {
	if refID == "" {
		return
	}
	if s.feed != nil {
		if _, err := s.feed.Append(ctx, userID, typ, refID, payload); err != nil {
			s.log.Warn("failed to append user event",
				"user_id", userID, "type", string(typ), "ref_id", refID, "err", err)
		}
	}
	if s.bus != nil {
		s.bus.Publish(userID, realtime.Event{Type: string(typ), RefID: refID, Payload: payload})
	}
}

// publishAgentReject 发布一条代理拒绝事件（票 27）：与 agent.message 同一
// 模式——先落 user_events（长轮询按游标权威读取），再经进程内总线唤醒
// 等待中的长轮询。feed 缺省（最小装配）时只发总线信号。
func (s *Service) publishAgentReject(ctx context.Context, userID string, typ model.UserEventType, rowID, code string) {
	s.publishUserEvent(ctx, userID, typ, rowID, map[string]any{
		"claude_session_id": rowID,
		"code":              code,
	})
}
