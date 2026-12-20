// interject.go 是会话详情的插话块（票 67，spec 决策 76）：判定"这条页面
// 能不能留话给电脑上的对话"，并把本机行的状态、值守挂起倒计时与挂起提醒
// 一并带给网页。纯读：不写库、不发事件。
//
// 解析规则（规划 §0 第 2 条）：页面行是 hooks 用途的本机行 → 就是它；
// 页面行是只读跟随行 → 取同一会话键下属主 hooks 用途里 last_event_at 最
// 新的一条（多个 hooks 接入码会在同键上有多行）；没有 → enabled=false
// （没有装 Hermes hook 的电脑条目，指令只在 hook 事件到达时才有送达时
// 机）。代理行（view_only=false 的远程对话）不适用，整块为 nil。
//
// 查询降级（票 67 审查）：详情的附加查询一旦出错不拖垮整个详情——记一条
// Warn，按不可插话处理。不能把"能插话"误判成"不能"比 5xx 更误导，但详情
// 是高频接口、此前提醒表的故障不影响它，这里折中为降级并留日志。
package sessions

import (
	"context"
	"errors"

	"git.podcode.net/podcode/hermes/model"
)

// HoldReader 是值守挂起提醒的读取能力（票 67），由 repository/notice.Store
// 实现（只取提醒 ID，不解密正文）。缺省（nil，最小装配）时不算挂起字段：
// hold_until 照常来自行上的 followup_until，hold_notice_id 恒为空，不影响
// enabled 的判定。
type HoldReader interface {
	GetActiveHoldBySession(ctx context.Context, userID, claudeSessionID string) (*model.Notice, error)
}

// interjectViewOf 拼一条页面行的 interject 块；不适用返回 nil（传输层输出
// null）。本机行解析或挂起提醒查询失败时降级为不可插话（enabled=false、
// 其余字段为空）并记 Warn。
func (s *Service) interjectViewOf(ctx context.Context, userID string, view *model.ClaudeSessionView) *model.InterjectView {
	if !view.ClaudeSession.ViewOnly {
		switch view.TokenPurpose {
		case model.APITokenPurposeHooks:
			// 本机行：就是它本身。
		case model.APITokenPurposeAgent:
			// 已接管或普通远程对话：发消息照旧走 message.send，没有插话。
			return nil
		default:
			// 接入码已删除（用途查不到）或其他未知用途：与插话接口的 409
			// 一致，不可插话——不按会话键去别处找本机行。
			return &model.InterjectView{Enabled: false}
		}
	}
	local := view.ClaudeSession
	localState := view.ClaudeSession.State // hooks 行的 state 已在 correctViews 校正
	if view.ClaudeSession.ViewOnly {
		// 只读跟随行：按会话键找本机行（last_event_at 最新的在前）。
		rows, err := s.sessions.ListHookRowsBySessionKey(ctx, userID, view.ClaudeSession.SessionKey)
		if err != nil {
			s.log.Warn("failed to list hook rows for interject; marking not interjectable",
				"user_id", userID, "session_id", view.ClaudeSession.ID, "err", err)
			return &model.InterjectView{Enabled: false}
		}
		if len(rows) == 0 {
			// 电脑上的条目没有本机行：没有 hook 就没有送达时机。
			return &model.InterjectView{Enabled: false}
		}
		local = rows[0]
		localState = EffectiveSessionState(local.State, local.EndedAt, 0)
	}
	out := &model.InterjectView{
		Enabled:        true,
		LocalSessionID: local.ID,
		State:          localState,
	}
	if now := s.clock.Now(); local.FollowupUntil != nil && local.FollowupUntil.After(now) {
		at := *local.FollowupUntil
		out.HoldUntil = &at
		// 挂起提醒只在未到期的挂起窗口里才查（没有挂起就不发这条查询：
		// 详情是高频接口）；仓储只取 ID，不解密正文。
		if s.holds != nil {
			notice, err := s.holds.GetActiveHoldBySession(ctx, userID, local.ID)
			if err != nil && !errors.Is(err, model.ErrNotFound) {
				s.log.Warn("failed to load active hold notice for interject; marking not interjectable",
					"user_id", userID, "session_id", local.ID, "err", err)
				return &model.InterjectView{Enabled: false}
			}
			if notice != nil {
				out.HoldNoticeID = notice.ID
			}
		}
	}
	return out
}
