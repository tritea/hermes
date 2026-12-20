// interject.go 是会话详情的插话块（票 67，spec 决策 76）：判定"这条页面
// 能不能留话给电脑上的对话"，并把本机行的状态、值守挂起倒计时与挂起提醒
// 一并带给网页。纯读：不写库、不发事件。
//
// 解析规则（规划 §0 第 2 条 + 票 68 审查第 13 条）：页面行是 hooks 用途的
// 本机行 → 就是它；页面行是只读跟随行 → 取同一会话键下属主 hooks 用途里
// last_event_at 最新的主行（多个 hooks 接入码会在同键上有多行）；页面行是
// 非只读的代理行（如接管行）时，网页这边的进程还在驱动（running/waiting）
// → 不适用（整块为 nil，直接发消息即可）；进程没在驱动（idle/ended）→ 与
// 只读跟随行同一规则按本机主行给出（电脑上的窗口可能在写，可以留话）。没有
// 本机主行 → enabled=false（没有装 Hermes hook 的电脑条目，指令只在 hook
// 事件到达时才有送达时机）。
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

// latestMainLocalRow 从 ListHookRowsBySessionKey 的结果（last_event_at 最新
// 的在前）里取第一条主行（agent_id 为空；子代理行不参与）。没有返回 false。
func latestMainLocalRow(rows []model.ClaudeSession) (model.ClaudeSession, bool) {
	for i := range rows {
		if rows[i].AgentID == "" {
			return rows[i], true
		}
	}
	return model.ClaudeSession{}, false
}

// interjectViewOf 拼一条页面行的 interject 块；不适用返回 nil（传输层输出
// null）。本机行解析或挂起提醒查询失败时降级为不可插话（enabled=false、
// 其余字段为空）并记 Warn。
func (s *Service) interjectViewOf(ctx context.Context, userID string, view *model.ClaudeSessionView) *model.InterjectView {
	row := view.ClaudeSession
	var local model.ClaudeSession
	var localState string
	resolveFromHookRows := func() *model.InterjectView {
		rows, err := s.sessions.ListHookRowsBySessionKey(ctx, userID, row.SessionKey)
		if err != nil {
			s.log.Warn("failed to list hook rows for interject; marking not interjectable",
				"user_id", userID, "session_id", row.ID, "err", err)
			return &model.InterjectView{Enabled: false}
		}
		picked, ok := latestMainLocalRow(rows)
		if !ok {
			// 电脑上的条目没有本机行：没有 hook 就没有送达时机。
			return &model.InterjectView{Enabled: false}
		}
		local = picked
		localState = EffectiveSessionState(local.State, local.EndedAt, 0)
		return nil
	}

	if row.ViewOnly {
		// 只读跟随行：按会话键找本机主行。
		if degraded := resolveFromHookRows(); degraded != nil {
			return degraded
		}
	} else {
		switch view.TokenPurpose {
		case model.APITokenPurposeHooks:
			// 本机行：就是它本身。
			local = row
			localState = row.State // hooks 行的 state 已在 correctViews 校正
		case model.APITokenPurposeAgent:
			// 非只读代理行：网页进程还在驱动（running/waiting）时直接发消息，
			// 不适用插话；没在驱动（idle/ended）时和只读行一样按本机主行给出。
			driving := row.EndedAt == nil &&
				(row.State == model.ClaudeSessionStateRunning || row.State == model.ClaudeSessionStateWaiting)
			if driving {
				return nil
			}
			if degraded := resolveFromHookRows(); degraded != nil {
				return degraded
			}
		default:
			// 接入码已删除（用途查不到）或其他未知用途：与插话接口的 409
			// 一致，不可插话——不按会话键去别处找本机行。
			return &model.InterjectView{Enabled: false}
		}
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
