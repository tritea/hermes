// 帧分发与 messages.append 处理（票 01）：seq 幂等、封闭词汇校验、
// 同一事务里落库与发事件。
package agentserver

import (
	"context"
	"errors"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
)

// dispatch 处理一帧：messages.append 落库+事件；pong 静默（保活语义）；
// 其他类型回错误帧但不断开。返回值是需要回给代理的错误帧（nil 表示无）。
func (s *Service) dispatch(ctx context.Context, tok model.APIToken, frame Frame, watermark *int64) *Frame {
	switch frame.Type {
	case FrameMessagesAppend:
		return s.handleAppend(ctx, tok, frame, watermark)
	case FramePong:
		return nil // 保活应答：静默处理，不回应、不断开
	default:
		// 未知帧（含认证后的重复 auth）：回错误帧但不断开。
		return s.unknownFrame(frame)
	}
}

// unknownFrame 构造未知帧的错误帧：连接保持打开，代理据此知道该类型
// 未被服务端接受。
func (s *Service) unknownFrame(frame Frame) *Frame {
	return &Frame{Type: FrameError, Error: "unknown_frame", Received: frame.Type}
}

// invalidFrame 构造校验失败的错误帧：连接保持打开。
func (s *Service) invalidFrame(frame Frame) *Frame {
	return &Frame{Type: FrameError, Error: "invalid_frame", Received: frame.Type}
}

// handleAppend 处理 messages.append：seq 幂等（只认水位+1，重复/乱序/
// 跳号一律丢弃）、封闭词汇校验、同一事务里落库与发事件。校验失败不推进
// 水位（代理修正后按同一 seq 重发）；落库失败也不推进，代理可安全重发。
// 返回给代理的错误帧（nil 表示成功或已幂等丢弃）。
func (s *Service) handleAppend(ctx context.Context, tok model.APIToken, frame Frame, watermark *int64) *Frame {
	if frame.Seq != *watermark+1 {
		return nil // WHY：帧序号重复/乱序/跳号按幂等丢弃（ADR-0013、spec 5）
	}
	if frame.ClaudeSessionID == "" || len(frame.Messages) == 0 {
		return s.invalidFrame(frame)
	}
	msgs := make([]model.AgentMessage, 0, len(frame.Messages))
	for _, m := range frame.Messages {
		if issues := model.ValidateAgentMessage(m.Role, m.ContentType); len(issues) > 0 {
			return s.invalidFrame(frame)
		}
		msgs = append(msgs, model.AgentMessage{
			Role:        m.Role,
			ContentType: m.ContentType,
			Text:        []byte(m.Text),
			CreatedAt:   s.clock.Now(),
		})
	}
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		rows, err := s.store.AppendMessages(ctx, tok.UserID, frame.ClaudeSessionID, msgs)
		if err != nil {
			return err
		}
		maxSeq := int64(0)
		for _, row := range rows {
			if row.Seq > maxSeq {
				maxSeq = row.Seq
			}
		}
		_, errAppend := s.feed.Append(ctx, tok.UserID, model.UserEventAgentMessage,
			frame.ClaudeSessionID, map[string]any{
				"claude_session_id": frame.ClaudeSessionID,
				"max_seq":           maxSeq,
			})
		if errAppend != nil {
			return fmt.Errorf("failed to append agent.message event: %w", errAppend)
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			// 会话不存在或不属于该属主：不给代理探测别人会话的机会。
			return &Frame{Type: FrameError, Error: "unknown_session", Received: FrameMessagesAppend}
		}
		s.log.Warn("failed to append agent messages",
			"token_id", tok.ID, "session_id", frame.ClaudeSessionID, "err", err)
		return &Frame{Type: FrameError, Error: "internal", Received: FrameMessagesAppend}
	}
	*watermark = frame.Seq
	return nil
}
