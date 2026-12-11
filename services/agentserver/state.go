// 代理上报的会话状态处理（票 02）：把代理托管的 claude 子进程生命周期
// （spawning/running/idle/exited/error）映射到会话行的封闭词汇并落行。
// 映射规则：spawning/running→running（进程在、工作在推进）；idle 照存；
// exited/error→ended 并记结束时间点——web 端据此显示可 resume
// （ADR-0014：代理托管的会话可原地续开）。
package agentserver

import (
	"context"
	"errors"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services/notices"
)

// SessionStateWriter 是行状态写入能力，由 repository/session 实现。
// userID 条件保证只能改属主的行（ADR-0006）。
type SessionStateWriter interface {
	// UpdateAgentSessionState 更新属主一行会话：claude 会话键（分叉续开后
	// 的新 ID 落到 targetRow，ADR-0014）、映射后的状态与结束时间点（nil 不动）。
	UpdateAgentSessionState(ctx context.Context, userID, rowID, sessionKey, state string, endedAt *time.Time) error
	// EndActiveSessionsByToken 把一个代理 Token 名下未结束的会话标记结束：
	// 代理连接下线时“web 显示离线”（票 02 验收）。返回受影响行数（诊断）。
	EndActiveSessionsByToken(ctx context.Context, tokenID string, at time.Time) (int64, error)
}

// handleSessionState 处理 session.state：行查找走属主条件，状态映射后落行。
// 行不存在按 unknown_session 回错误帧（代理的行 ID 只能来自服务器下发的
// 指令，对不上说明状态漂移，不给探测别人会话的通道）。
//
// 更新前先读一次行状态：一轮结束提醒的判定以“迁移前状态”为准（票 06），
// 读失败按与更新相同的错误帧语义返回。更新成功后尽力创建提醒——提醒失败
// 只记日志，不把已成功的状态更新变成错误帧。
func (s *Service) handleSessionState(ctx context.Context, tok model.APIToken, frame Frame, watermark *int64) *Frame {
	// WHY 严格 seq 门放在最前：与其他业务帧同一口径（只认水位+1）。修复前
	// 无条件 *watermark = frame.Seq 跳号推进，会掩盖与保活帧之间的序号错位
	// （票 07）——重复/乱序的 state 不落行、不推进，代理重发无害。
	if frame.Seq != *watermark+1 {
		return nil
	}
	if !IsAgentSessionState(frame.State) || frame.SessionRowID == "" {
		return s.invalidFrame(frame)
	}
	rowState, ended := mapAgentSessionState(frame.State)
	if rowState == "" {
		return nil // 防御分支：封闭词汇已在上面拦下
	}
	prior := ""
	if s.sessions != nil {
		existing, err := s.sessions.GetOwnedSession(ctx, tok.UserID, frame.SessionRowID)
		if err != nil {
			if errors.Is(err, model.ErrNotFound) {
				// 行不存在或不属该属主：不给代理探测别人会话的通道。
				return &Frame{Type: FrameError, Error: "unknown_session", Received: FrameSessionState}
			}
			s.log.Warn("failed to load agent session state",
				"token_id", tok.ID, "row_id", frame.SessionRowID, "err", err)
			return &Frame{Type: FrameError, Error: "internal", Received: FrameSessionState}
		}
		prior = existing.State
	}
	var endedAt *time.Time
	if ended {
		t := s.clock.Now()
		endedAt = &t
	}
	err := s.states.UpdateAgentSessionState(ctx, tok.UserID, frame.SessionRowID, frame.ClaudeSessionID, rowState, endedAt)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			// 行不存在或不属该属主：不给代理探测别人会话的通道。
			return &Frame{Type: FrameError, Error: "unknown_session", Received: FrameSessionState}
		}
		s.log.Warn("failed to update agent session state",
			"token_id", tok.ID, "row_id", frame.SessionRowID, "err", err)
		return &Frame{Type: FrameError, Error: "internal", Received: FrameSessionState}
	}
	*watermark = frame.Seq
	// 提醒是尽力而为：放在水位推进之后，失败不影响状态更新（票 06）。
	s.notifyTurnFinished(ctx, tok, frame, prior, rowState)
	return nil
}

// shouldNotifyTurnFinished 报告一次状态迁移是否意味着一轮工作完成（票 06）。
// 只有 running/waiting→idle 才提醒：代理重连会重报当前状态（重连时服务器
// 已把未结束会话标 ended，见 onOffline），若 ended→idle 也提醒就会重复刷；
// idle→idle 是常态重报。纯函数，表驱动覆盖。
func shouldNotifyTurnFinished(prior, next string) bool {
	if next != model.ClaudeSessionStateIdle {
		return false
	}
	return prior == model.ClaudeSessionStateRunning || prior == model.ClaudeSessionStateWaiting
}

// notifyTurnFinished 在 running/waiting→idle 后创建一条 turn_finished 提醒
// 并立即通知（spec 3 决策 10：无挂起窗口——web 输入框即常开续聊通道）。
// 尽力而为：依赖缺省（最小装配）直接跳过；读行/读消息/创建提醒的任何
// 失败都只记日志，绝不让已经成功的 session.state 更新失败。
//
// 时序假设：代理在轮边界（result）先把本批 assistant 文本经 messages.append
// 发出，再上报 session.state idle（agent/session.go 的 result 分支），两者
// 走同一条顺序出站队列；因此这里读到的“最后一条 assistant 文本”就是本轮
// 的最终回复。
func (s *Service) notifyTurnFinished(ctx context.Context, tok model.APIToken, frame Frame, prior, next string) {
	if s.notices == nil || s.sessions == nil || !shouldNotifyTurnFinished(prior, next) {
		return
	}
	var last string
	if s.messages != nil {
		text, err := s.messages.LatestAssistantText(ctx, tok.UserID, frame.SessionRowID)
		if err != nil {
			s.log.Warn("failed to read latest assistant message for turn-finished notice",
				"token_id", tok.ID, "row_id", frame.SessionRowID, "err", err)
		} else {
			last = text
		}
	}
	// 重新读一次行：notice 的 session 块要用更新后的状态与键。
	sess, err := s.sessions.GetOwnedSession(ctx, tok.UserID, frame.SessionRowID)
	if err != nil {
		s.log.Warn("failed to load session for turn-finished notice",
			"token_id", tok.ID, "row_id", frame.SessionRowID, "err", err)
		return
	}
	sessionID := frame.ClaudeSessionID
	if sessionID == "" {
		sessionID = sess.SessionKey
	}
	if _, err := s.notices.CreateTurnFinished(ctx, notices.TurnFinishedInput{
		UserID:               tok.UserID,
		ClaudeSessionID:      sessionID,
		Session:              *sess,
		ProjectName:          sess.ProjectName,
		LastAssistantMessage: last,
		NotBefore:            nil, // 无挂起窗口：立即通知
	}); err != nil {
		s.log.Warn("failed to create turn-finished notice",
			"token_id", tok.ID, "row_id", frame.SessionRowID, "err", err)
	}
}

// mapAgentSessionState 把代理侧状态词汇映射到会话行封闭词汇。
// 返回 rowState 与是否记结束时间点；空串表示未知状态（不改行）。
func mapAgentSessionState(state string) (string, bool) {
	switch state {
	case SessionStateSpawning, SessionStateRunning:
		return model.ClaudeSessionStateRunning, false
	case SessionStateIdle:
		return model.ClaudeSessionStateIdle, false
	case SessionStateExited, SessionStateError:
		return model.ClaudeSessionStateEnded, true
	default:
		return "", false
	}
}
