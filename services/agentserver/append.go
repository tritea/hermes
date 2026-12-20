// 帧分发与 messages.append 处理（票 01）：seq 幂等、封闭词汇校验、
// 同一事务里落库与发事件。
package agentserver

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/realtime"
)

// dispatch 处理一帧：messages.append 落库+事件；session.state 落行；
// whitelist.announce 登记；pong/ping/error 静默（保活与代理侧回执语义）；
// 其他类型回错误帧但不断开。返回值是需要回给代理的错误帧（nil 表示无）。
func (s *Service) dispatch(ctx context.Context, tok model.APIToken, frame Frame, watermark *int64) *Frame {
	switch frame.Type {
	case FrameMessagesAppend:
		return s.handleAppend(ctx, tok, frame, watermark)
	case FrameMessagesDelta:
		return s.handleMessagesDelta(ctx, tok, frame, watermark)
	case FrameSessionState:
		if s.states == nil {
			return nil // 最小装配没有行写入依赖：忽略状态帧（单测场景）
		}
		return s.handleSessionState(ctx, tok, frame, watermark)
	case FramePermissionRequest:
		if s.permissions == nil || s.sessions == nil {
			return s.unknownFrame(frame) // 最小装配没有权限桥接依赖（单测场景）
		}
		return s.handlePermissionRequest(ctx, tok, frame, watermark)
	case FrameWhitelistAnnounce:
		return s.handleAnnounce(tok.ID, frame, watermark)
	case FrameResumableReport:
		// 可续开查询的回报（票 05b）：只投递给等待中的 HTTP 请求；对不上
		// request_id 的迟到报告只记日志（水位照常推进）。
		return s.handleResumableReport(tok, frame, watermark)
	case FrameDirReport:
		// 子目录列举的回报（票 12）：只投递给等待中的 HTTP 请求；对不上
		// request_id 的迟到报告只记日志（水位照常推进）。
		return s.handleDirReport(tok, frame, watermark)
	case FrameFoldersReport:
		// 目录索引的回报（票 43 增补）：与其余报告同一投递/清理模式。
		return s.handleFoldersReport(tok, frame, watermark)
	case FrameImageChunk:
		// 实时图片块（票 54）：投递给等待中的取图请求；未知/已结束的
		// request_id 记日志丢弃（水位照常推进）。
		return s.handleImageChunk(tok, frame, watermark)
	case FramePairResult:
		// 配对回执（票 24）：投递给等待中的配对端点；迟到/未知丢弃（水
		// 位照常推进）。
		return s.handlePairResult(tok, frame, watermark)
	case FrameSessionModelResult:
		// 模型切换应答（票 58）：投递给等待中的 HTTP 请求；迟到/未知丢弃
		// （水位照常推进，与其余报告帧一致）。
		return s.handleModelResult(tok, frame, watermark)
	case FrameInstructionResult:
		// 插话应答（票 67）：投递给等待中的 HTTP 请求；迟到/未知丢弃（水位
		// 照常推进，与其余报告帧一致）。
		return s.handleInterjectResult(tok, frame, watermark)
	case FrameDevicesReport:
		// 已配对设备清单（票 24）：按 Token 登记展示；撤销只能在本机。
		return s.handleDevicesReport(tok, frame, watermark)
	case FramePong, FramePing, FrameError:
		// ping：代理的保活（票 02 起代理定时发），静默处理。
		// error：代理对服务器指令的回执，服务器侧只记日志，不回应——
		// 回应会造成错误帧乒乓。
		if frame.Type == FrameError {
			s.log.Warn("agent reported error frame",
				"token_id", tok.ID, "error", frame.Error, "received", frame.Received)
			// 票 24：验签/防重放失败是安全事件——尽力而为发一条安全提醒
			// （未接线时只记日志，不拖垮通道）。
			if frame.Error == ErrInvalidSignatureAgent || frame.Error == ErrInvalidApprovalAgent {
				s.alertSecurity(ctx, tok.UserID, frame)
			}
			// 票 27：把会话/消息类拒绝变成用户可见结果（收敛 ended、发事件）。
			s.handleAgentError(ctx, tok, frame)
		}
		// WHY 推进水位：代理的出站写循环给每一帧盖连接内自增 seq，保活帧
		// 与错误回执也消耗序号（agent/client.go 的 clientSeq）。这里不推进
		// 的话，紧随其后的业务帧（seq == 水位+1 的严格门）会永久错位被
		// 静默吞掉——票 07 实测根因：ping 之后的第一条 messages.append
		// 整条丢失，无日志、无错误帧。Seq>0 才推进：没有 seq 的帧不占号。
		if frame.Seq > 0 {
			*watermark = frame.Seq
		}
		return nil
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
		// 票 33：origin 是来源标注封闭词汇（空/local_window），词汇外整帧拒
		// 收（与 role/content_type 同一校验口径——封闭词汇只增不改）。
		if !model.IsValidAgentMessageOrigin(m.Origin) {
			return s.invalidFrame(frame)
		}
		// 票 64：uuid 是消息的幂等键（可选字段）——空串合法（缺省即旧语
		// 义）；否则 1–128 字符且只含字母数字与 : # . _ -。违规整帧拒收（与
		// origin 同口径）。
		if !model.IsValidAgentMessageSourceUUID(m.UUID) {
			return s.invalidFrame(frame)
		}
		// 票 54（ADR-0015）：content_type=image 的消息只允许携带占位 JSON
		// （≤ ImagePlaceholderMaxBytes 且能严格解析）——图片字节永远不进
		// 服务器，防有 bug 的代理把 base64 塞进来。
		if m.ContentType == model.AgentMessageContentTypeImage {
			if err := validateImagePlaceholderText(m.Text); err != nil {
				s.log.Warn("rejected invalid image placeholder",
					"token_id", tok.ID, "session_id", frame.ClaudeSessionID, "err", err)
				return s.invalidFrame(frame)
			}
		}
		msgs = append(msgs, model.AgentMessage{
			Role:        m.Role,
			ContentType: m.ContentType,
			Text:        []byte(m.Text),
			CreatedAt:   s.msgTime(m.CreatedAt),
			Origin:      m.Origin,
			SourceUUID:  m.UUID,
		}) // WHY created_at 优先采信代理归一化时刻：比服务端时钟更接近真实发生点
	}
	// maxSeq 是本帧真正落库的最大序号；0 表示整帧都被去重（没有事件可通
	// 知）。提交后据此往总线发一条唤醒（见函数末尾）。
	var maxSeq int64
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		rows, err := s.store.AppendMessages(ctx, tok.UserID, frame.ClaudeSessionID, msgs)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			// 票 64：整帧都被去重跳过——不发 agent.message 事件（网页不会
			// 被一次空转唤醒）；水位照常推进（本函数末尾），代理不用重发。
			return nil
		}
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
	if err == nil && maxSeq > 0 {
		// 票 65 审查：只读跟随行有新消息落库后刷新 last_event_at——无关联的
		// 跟随行按“最后一次同步 30 天后”清理（会话行的 ended_at 是建行时刻，
		// 不会随同步推进）。失败只记日志：消息已提交，不因此回错误帧。
		if s.sessionAdmin != nil {
			if err := s.sessionAdmin.TouchViewOnlySessionLastEventAt(ctx, tok.UserID, frame.ClaudeSessionID, s.clock.Now()); err != nil {
				s.log.Warn("failed to touch view-only session last_event_at",
					"token_id", tok.ID, "session_id", frame.ClaudeSessionID, "err", err)
			}
		}
		if s.bus != nil {
			// 提交后唤醒等待中的长轮询。agent.message 与消息在同一事务里写入，
			// userfeed 只在没有外层事务时才发提交后唤醒——这里不发的话，没有
			// 流式增量顺带唤醒的消息（电脑上的窗口写入、跟随的尾部同步）要等
			// 这一轮 25 秒的长轮询到期才会到网页（票 64）。
			s.bus.Publish(tok.UserID, realtime.Event{
				Type:    string(model.UserEventAgentMessage),
				RefID:   frame.ClaudeSessionID,
				Payload: map[string]any{"claude_session_id": frame.ClaudeSessionID, "max_seq": maxSeq},
			})
		}
	}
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

// msgTime 把代理上报的 created_at（RFC3339）转成时间；不可解析或缺失时
// 回业务时钟——两台机器的时钟差异远小于丢一条消息时间戳的代价，缺失
// 不拦帧。
func (s *Service) msgTime(raw string) time.Time {
	if raw == "" {
		return s.clock.Now()
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return s.clock.Now()
	}
	return t.UTC()
}
