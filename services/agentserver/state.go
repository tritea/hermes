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
	// UpdateAgentSessionStateFromViewOnly 是只读跟随行第一次起进程时的合并
	// 更新（票 65 审查）：去掉 view_only、同步标题与写新状态合并为一次更新。
	UpdateAgentSessionStateFromViewOnly(ctx context.Context, userID, rowID, sessionKey, state string, endedAt *time.Time, title *string) error
	// EndActiveSessionsByToken 把一个代理 Token 名下未结束的会话标记结束：
	// 代理连接下线时“web 显示离线”（票 02 验收）。返回被结束的行（票 35：
	// 离线结束要对每行发布 agent.session_ended，发布方需要行 ID 与属主）。
	EndActiveSessionsByToken(ctx context.Context, tokenID string, at time.Time) ([]model.ClaudeSession, error)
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
	var existing *model.ClaudeSession
	if s.sessions != nil {
		row, err := s.sessions.GetOwnedSession(ctx, tok.UserID, frame.SessionRowID)
		if err != nil {
			if errors.Is(err, model.ErrNotFound) {
				// 行不存在或不属该属主：不给代理探测别人会话的通道。
				return &Frame{Type: FrameError, Error: "unknown_session", Received: FrameSessionState}
			}
			s.log.Warn("failed to load agent session state",
				"token_id", tok.ID, "row_id", frame.SessionRowID, "err", err)
			return &Frame{Type: FrameError, Error: "internal", Received: FrameSessionState}
		}
		existing = row
		prior = row.State
	}
	// 票 75：空闲退场的 exited 收敛为 idle——不写 ended_at、不发“已结束”
	// 事件（shouldNotifySessionEnded 只对 next=ended 发布），行照常留在“打
	// 开着的对话”组；下一条消息走既有的自动续开（票 10 场景 C）。老代理不
	// 带 reason、reason 缺省或未知值都走上面的普通映射（ended），行为不变。
	// 票 75 审查：已被用户/服务器结束的行（prior=ended）不被迟到的空闲退
	// 场帧复活（也覆盖重放帧）。
	if idleExitConverged(frame.State, frame.Reason) && prior != model.ClaudeSessionStateEnded {
		rowState = model.ClaudeSessionStateIdle
		ended = false
	}
	var endedAt *time.Time
	if ended {
		t := s.clock.Now()
		endedAt = &t
	}
	// 票 65：只读跟随行第一次收到代理上报的非 ended 状态（接管起进程）——
	// 去 view_only、同步本机行当前标题与写新状态合并成一次更新，避免两步
	// 之间失败留下“view_only 为假且已结束”的空白远程对话。ended 重报
	// （spawn 失败/退出）不清标记，失败的接管不留痕。
	clearViewOnly := existing != nil && existing.ViewOnly && rowState != model.ClaudeSessionStateEnded
	var updateErr error
	if clearViewOnly {
		title := s.localTitleForFollow(ctx, tok, existing)
		updateErr = s.states.UpdateAgentSessionStateFromViewOnly(ctx, tok.UserID,
			frame.SessionRowID, frame.ClaudeSessionID, rowState, endedAt, title)
	} else {
		updateErr = s.states.UpdateAgentSessionState(ctx, tok.UserID,
			frame.SessionRowID, frame.ClaudeSessionID, rowState, endedAt)
	}
	err := updateErr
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
	// 票 35 实测补遗：代理上报的 exited/error 把 running/waiting 行收敛
	// ended 时同样发布 agent.session_ended——claude 崩溃/被杀后没有 result
	// 消息跟随（无 agent.message、无 turn_finished），不补这条事件打开中的
	// 页面会停在“正在工作”，与 onOffline 同症状的另一条路径。两路谁先到
	// 谁发布，另一路查不到活动行/转换不发生，天然不重复。尽力而为：发布
	// 失败只记日志（publishUserEvent 内部处理），不回滚已落库的状态。
	if shouldNotifySessionEnded(prior, rowState) {
		s.publishAgentSessionEnded(ctx, tok.UserID, frame.SessionRowID)
	}
	return nil
}

// localTitleForFollow 取只读跟随行指向的本机行当前标题（票 65）：有指向时
// 读本机行标题一并抄过来；没有指向或读取失败返回 nil（读取失败只记日志）。
func (s *Service) localTitleForFollow(ctx context.Context, tok model.APIToken, existing *model.ClaudeSession) *string {
	if existing.FollowsSessionID == "" || s.sessions == nil {
		return nil
	}
	local, err := s.sessions.GetOwnedSession(ctx, tok.UserID, existing.FollowsSessionID)
	if err != nil {
		s.log.Warn("failed to load local session title for clearing view_only",
			"token_id", tok.ID, "row_id", existing.ID,
			"local_row_id", existing.FollowsSessionID, "err", err)
		return nil
	}
	title := local.Title
	return &title
}

// shouldNotifySessionEnded 报告一次状态迁移是否意味着“会话被服务端/代理
// 侧结束”（票 35 实测补遗）。只有 running/waiting→ended 才发：重复的
// ended 上报（幂等重报）行早已收敛，idle→ended 没有停在“正在工作”的受
// 害者——都不发。纯函数，表驱动覆盖。
func shouldNotifySessionEnded(prior, next string) bool {
	if next != model.ClaudeSessionStateEnded {
		return false
	}
	return prior == model.ClaudeSessionStateRunning || prior == model.ClaudeSessionStateWaiting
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
// 票 14 起：创建前先做在场判定（userPresentForTurnFinished）——用户盯着
// 对话时每轮提醒是纯噪音，只有“可能已离开”（轮结束距最后一条 user 消息
// 超过 turn_notice_idle_minutes）才提醒。
//
// 时序假设：代理在轮边界（result）先把本批 assistant 文本经 messages.append
// 发出，再上报 session.state idle（agent/session.go 的 result 分支），两者
// 走同一条顺序出站队列；因此这里读到的“最后一条 assistant 文本”就是本轮
// 的最终回复。
func (s *Service) notifyTurnFinished(ctx context.Context, tok model.APIToken, frame Frame, prior, next string) {
	if s.notices == nil || s.sessions == nil || !shouldNotifyTurnFinished(prior, next) {
		return
	}
	if !s.userPresentForTurnFinished(ctx, tok, frame) {
		return // 用户在场活跃对话：不建行、不发通知、不发事件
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

// userPresentForTurnFinished 判定这一轮结束要不要按“用户在场”抑制提醒
// （票 14，方案 2）：本轮开始 = 该会话最后一条 role=user 消息的时间，
// 本轮结束 = 现在；间隔 ≤ turn_notice_idle_minutes（用户设置，默认 10，
// 0 = 全部提醒）说明用户正盯着对话，抑制（返回 false——不建行、不发
// 通知、不发事件）；间隔 > 阈值说明用户可能已离开，返回 true 创建提醒。
//
// WHY 基准取 user 消息而不是最后一条消息：终稿 append 与轮结束同瞬
// （agent/session.go 的 result 分支先 append 后 state），按最后一条消息
// 判定间隔恒 ≈ 0，抑制会把所有提醒全部吞掉。
//
// 宁多勿漏（票面已定）：没有 user 消息（后台触发的会话）、消息查询失败、
// 阈值依赖缺省（最小装配）或阈值读取失败，一律返回 true 创建提醒——
// 提醒多一条是噪音，漏一条是事故。
func (s *Service) userPresentForTurnFinished(ctx context.Context, tok model.APIToken, frame Frame) bool {
	if s.messages == nil {
		return true
	}
	lastUserAt, err := s.messages.LastUserMessageAt(ctx, tok.UserID, frame.SessionRowID)
	if err != nil {
		s.log.Warn("failed to read last user message for turn-finished suppression",
			"token_id", tok.ID, "row_id", frame.SessionRowID, "err", err)
		return true
	}
	if lastUserAt == nil {
		return true // 后台触发的会话没有 user 消息：按离开处理
	}
	threshold := 0 // 阈值缺省/读取失败都按 0：全部提醒（宁多勿漏）
	if s.turnIdleSettings != nil {
		v, err := s.turnIdleSettings.TurnNoticeIdleMinutes(ctx, tok.UserID)
		if err != nil {
			s.log.Warn("failed to read turn notice idle minutes for turn-finished suppression",
				"token_id", tok.ID, "row_id", frame.SessionRowID, "err", err)
			return true
		}
		threshold = v
	}
	return shouldNotifyTurnFinish(s.clock.Now().Sub(*lastUserAt), threshold)
}

// shouldNotifyTurnFinish 报告“离开间隔”是否超过在场阈值（票 14）。纯函数
// 表驱动覆盖（state_internal_test.go）。用时长而不是整型分钟数：整型截断
// 会把 10 分 01 秒错算成 10 分，恰好压线时判定语义就反了。
func shouldNotifyTurnFinish(idle time.Duration, thresholdMinutes int) bool {
	if thresholdMinutes <= 0 {
		return true // 0 = 每轮都提醒；负值按同一口径防御
	}
	return idle > time.Duration(thresholdMinutes)*time.Minute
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

// idleExitConverged 报告一帧 exited 是否为空闲退场（票 75）：state 恰为
// exited 且 reason 恰为 idle 才收敛；其余 reason（缺省/未知值）按老语义
// ended——未知值不当 idle 处理，宁可多结束不误留。
func idleExitConverged(frameState, reason string) bool {
	return frameState == SessionStateExited && reason == SessionExitReasonIdle
}
