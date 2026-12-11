// messages.delta 的处理（票 07）：实时流式增量的校验与总线发布。不落库、
// 不发 user_events——增量是易失的实时信号，权威终稿由 messages.append
// 落库并发 agent.message 事件（delta.go 只做转发旁路）。
package agentserver

import (
	"context"
	"errors"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/realtime"
)

// handleMessagesDelta 处理 messages.delta：严格 seq 门（与 append 同一口径，
// 重复/乱序/跳号幂等丢弃）；属主校验与 append 同语义——行不存在或不属该
// Token 的属主一律 unknown_session，不给代理探测别人会话的通道。
//
// WHY 不落库、不发 user_events：增量是易失的实时信号，只服务“逐字到达”的
// 流式渲染；终稿由 messages.append 权威落库并发 agent.message 事件。断线、
// 刷新与重连的补全都靠终稿，增量不参与持久化一致性（丢了无损）。
// 校验通过后发布总线事件（pkg/realtime，type=agent.delta），由事件流端点
// 透传给前端；总线缺省（最小装配）时帧按校验语义处理后丢弃。
func (s *Service) handleMessagesDelta(ctx context.Context, tok model.APIToken, frame Frame, watermark *int64) *Frame {
	if frame.Seq != *watermark+1 {
		return nil // WHY：重复/乱序/跳号按幂等丢弃（ADR-0013、票 07）
	}
	if frame.ClaudeSessionID == "" || frame.StreamID == "" || frame.Text == "" {
		return s.invalidFrame(frame)
	}
	if s.sessions != nil {
		if _, err := s.sessions.GetOwnedSession(ctx, tok.UserID, frame.ClaudeSessionID); err != nil {
			if errors.Is(err, model.ErrNotFound) {
				// 行不存在或不属该属主：不给代理探测别人会话的通道。
				return &Frame{Type: FrameError, Error: "unknown_session", Received: FrameMessagesDelta}
			}
			s.log.Warn("failed to load agent session for delta",
				"token_id", tok.ID, "row_id", frame.ClaudeSessionID, "err", err)
			return &Frame{Type: FrameError, Error: "internal", Received: FrameMessagesDelta}
		}
	}
	*watermark = frame.Seq
	if s.bus != nil {
		// claude_session_id 与 agent.message 事件载荷同口径（append 发的是
		// 会话行 ID，票 01 契约）：前端用同一个会话键匹配流式气泡与终稿。
		s.bus.Publish(tok.UserID, realtime.Event{
			Type:  realtime.EventAgentDelta,
			RefID: frame.ClaudeSessionID,
			Payload: map[string]any{
				"claude_session_id": frame.ClaudeSessionID,
				"stream_id":         frame.StreamID,
				"block_index":       frame.BlockIndex,
				"text":              frame.Text,
			},
		})
	}
	return nil
}
