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
func (s *Service) handleSessionState(ctx context.Context, tok model.APIToken, frame Frame, watermark *int64) *Frame {
	if !IsAgentSessionState(frame.State) || frame.SessionRowID == "" {
		return s.invalidFrame(frame)
	}
	rowState, ended := mapAgentSessionState(frame.State)
	if rowState == "" {
		return nil // 防御分支：封闭词汇已在上面拦下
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
	return nil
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
