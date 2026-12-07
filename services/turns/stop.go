// stop.go：HandleStop——ADR-0007 的值守分派与挂起循环。
package turns

import (
	"context"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	"git.podcode.net/podcode/hermes/services/instructions"
	"git.podcode.net/podcode/hermes/services/notices"
)

// StopInput 是一次 Stop 上报交给服务的全部信息：登记后的会话行（含唯一键，
// 状态改动按它写回）、解码后的载荷、入口记录 ID（指令的 delivered_event_id
// 记它——送达记录显示是哪次事件带走的）与这条上报所用 Token 的值守策略。
type StopInput struct {
	UserID      string
	Session     model.ClaudeSession
	Payload     model.StopPayload
	HookEventID string
	Policy      model.APITokenPolicy
}

// StopResult 是分派结果：封闭回应与入口记录的 outcome 词汇
// （held：这次调用被值守挂起；passed：立即放行）。
type StopResult struct {
	Response model.HookResponse
	Outcome  string
}

// 取消待发通知的原因（写进出站行的 last_error，排障可见）。
const (
	cancelReasonInstruction = "instruction continued the turn during stop hold"
	cancelReasonDisconnect  = "client disconnected during stop hold"
	cancelReasonEnded       = "user ended the stop hold"
)

// HandleStop 处理一轮工作结束（ADR-0007、ADR-0009）：
//  1. 值守关闭（默认）：立即回空回应，不建提醒、不发通知、不认领队列；
//     会话置 idle，排队指令留到下一次 UserPromptSubmit 送达。
//  2. 值守开启且队列里有指令：认领（via=turn_end）并带指令续做，
//     不开挂起窗口；会话回到 running。
//  3. 值守开启且队列空：创建 turn_finished 提醒（带最后一条回复），通知
//     按宽限入队（挂起时长小于宽限时取挂起结束时刻），然后把这次调用挂起
//     最多 stop_hold_seconds 秒。期间到达的指令认领（via=followup）、取消
//     待发通知并带指令续做；到点回空回应并把提醒标为“等待已结束”；
//     对端断开则取消待发通知后回空回应。stop_hook_active 不再特殊放行：
//     续做后的那次结束同样提醒（ADR-0009，“只要触发就提醒”）。
//
// 任何环节失败都不改变“回 200 空回应”的承诺：失败即退回（architecture.md
// 第 1 节），并尽量把会话停在 idle。
func (s *Service) HandleStop(ctx context.Context, in StopInput) (StopResult, error) {
	// ADR-0008：带"一轮结束"时机的排队指令在任何值守状态下都先认领——
	// 这是用户提前布置的续做，值守关闭也生效（认领只回 block，不挂起、
	// 不发通知）。认领失败按空队列继续（失败即退回：降级为放行，绝不让
	// Claude Code 卡在结束上）。
	claimed := s.claim(ctx, in.UserID, in.Session.ID, model.InstructionDeliveredViaTurnEnd, in.HookEventID)
	if claimed.Context != "" {
		s.patchSession(ctx, &in.Session, runningPatch())
		return StopResult{Response: model.BlockHookResponse(claimed.Context), Outcome: model.HookOutcomeHeld}, nil
	}
	// ADR-0007：值守关闭时 Stop 立即放行，不建提醒、不发通知。
	// presence 启发式已废除。
	if !in.Policy.WatchMode {
		s.patchSession(ctx, &in.Session, idlePatch())
		return StopResult{Response: model.EmptyHookResponse(), Outcome: model.HookOutcomePassed}, nil
	}
	// ADR-0009：stop_hook_active 不再特殊放行——续做后的那次结束也是
	// 一轮工作的结束，队列空就照样提醒并挂起（只要触发就提醒）。
	return s.holdStop(ctx, in)
}

// holdStop 是值守开启的 Stop 路径：创建提醒、按宽限入队通知，然后挂起
// 调用等待指令到达、挂起到点或对端断开。
func (s *Service) holdStop(ctx context.Context, in StopInput) (StopResult, error) {
	params := s.stopParamsFor(ctx, in.UserID)
	// 时长按 Token 策略的取值范围收紧（15–600，默认 300）：HTTP 路径已由
	// APIToken.Policy() 归一化，这里再兜一层直接调用方。
	holdSeconds := in.Policy.StopHoldSeconds
	if holdSeconds < model.APITokenStopHoldMinSeconds || holdSeconds > model.APITokenStopHoldMaxSeconds {
		holdSeconds = model.APITokenStopHoldDefaultSeconds
	}
	hold := time.Duration(holdSeconds) * time.Second
	now := s.clock.Now()
	// 通知在宽限后发出；挂起时长比宽限短时，等挂起结束再发（否则通知
	// 会在还能续做的时候打扰用户）。
	notBefore := now.Add(params.grace)
	if hold < params.grace {
		notBefore = now.Add(hold)
	}
	// 订阅先于写库：指令“落库 → 发布总线”发生在行可见之后，先订阅保证
	// 唤醒事件不会丢（丢事件的兜底是挂起计时器）。总线不可用时只等计时器。
	var sub *realtime.Subscription
	var subC <-chan realtime.Event
	if s.bus != nil {
		sub = s.bus.Subscribe(in.UserID)
		defer sub.Close()
		subC = sub.C
	}
	notice, err := s.notices.CreateTurnFinished(ctx, notices.TurnFinishedInput{
		UserID:               in.UserID,
		ClaudeSessionID:      in.Session.ID,
		Session:              in.Session,
		ProjectName:          in.Session.ProjectName,
		LastAssistantMessage: in.Payload.LastAssistantMessage,
		NotBefore:            &notBefore,
	})
	if err != nil {
		// 提醒创建失败降级为放行（失败即退回）。
		s.log.Warn("failed to create turn-finished notice", "session_id", in.Session.ID, "err", err)
		s.patchSession(ctx, &in.Session, idlePatch())
		return StopResult{Response: model.EmptyHookResponse(), Outcome: model.HookOutcomePassed}, nil
	}
	// 状态登记不能跟着请求 context 一起死：对端在挂起途中断开时，登记用
	// 不受取消影响的 context；取消信号只留在下面的 select 里。
	dbCtx := context.WithoutCancel(ctx)
	// 挂起期间会话保持 running（§2.3 的 idle 是“一轮工作结束且不在追问
	// 窗口内”），followup_until 记挂起结束时刻；登记失败不影响继续等待。
	_ = s.patchSession(dbCtx, &in.Session, openWindowPatch(now.Add(hold)))
	timer := s.clock.After(hold)
	for {
		select {
		case <-timer:
			// 挂起到点，没有指令：回空回应，提醒标为“等待已结束”，
			// 已排定的通知照常发出。
			s.patchSession(dbCtx, &in.Session, idlePatch())
			if err := s.notices.MarkHoldEnded(dbCtx, in.UserID, notice.ID); err != nil {
				s.log.Warn("failed to mark notice hold ended",
					"session_id", in.Session.ID, "notice_id", notice.ID, "err", err)
			}
			return StopResult{Response: model.EmptyHookResponse(), Outcome: model.HookOutcomeHeld}, nil
		case <-ctx.Done():
			// 对端断开（Claude Code 超时或退出）：取消待发通知，回空
			// 回应（写不写出都一样），会话落回 idle。等待同样结束——收件箱
			// 的待处理卡片靠它从“等待中”移走。
			s.patchSession(dbCtx, &in.Session, idlePatch())
			s.cancelNotice(dbCtx, in.UserID, notice.ID, cancelReasonDisconnect)
			s.markHoldEnded(dbCtx, in.UserID, notice.ID)
			return StopResult{Response: model.EmptyHookResponse(), Outcome: model.HookOutcomeHeld}, nil
		case ev := <-subC:
			// 用户在收件箱点了“结束”（ADR-0011）：这一次等待就此收尾，
			// 回空回应让 Claude 停止本轮；其他会话的事件忽略。
			if ev.Type == realtime.EventStopHoldEnded && ev.RefID == notice.ID {
				s.patchSession(dbCtx, &in.Session, idlePatch())
				s.cancelNotice(dbCtx, in.UserID, notice.ID, cancelReasonEnded)
				s.markHoldEnded(dbCtx, in.UserID, notice.ID)
				return StopResult{Response: model.EmptyHookResponse(), Outcome: model.HookOutcomeHeld}, nil
			}
			// 其他总线事件都可能是本会话的指令到达：认领（via=followup）
			// 以数据库为准，认领不到（别人的指令、误唤醒）就继续等。
			claimed := s.claim(dbCtx, in.UserID, in.Session.ID, model.InstructionDeliveredViaFollowup, in.HookEventID)
			if claimed.Context == "" {
				continue
			}
			// 指令已认领：关窗、会话回到 running、取消待发通知，带指令续做。
			// 这次等待也结束了（被指令取代），提醒标为“等待已结束”。
			s.patchSession(dbCtx, &in.Session, runningPatch())
			s.cancelNotice(dbCtx, in.UserID, notice.ID, cancelReasonInstruction)
			s.markHoldEnded(dbCtx, in.UserID, notice.ID)
			return StopResult{Response: model.BlockHookResponse(claimed.Context), Outcome: model.HookOutcomeHeld}, nil
		}
	}
}

// markHoldEnded 把提醒标为“等待已结束”；失败只进日志（收尾路径不能让
// 一次上报失败）。到点、对端断开与指令续做三条收尾路径都调用。
func (s *Service) markHoldEnded(ctx context.Context, userID, noticeID string) {
	if err := s.notices.MarkHoldEnded(ctx, userID, noticeID); err != nil {
		s.log.Warn("failed to mark notice hold ended", "notice_id", noticeID, "err", err)
	}
}

// cancelNotice 取消提醒还没发出的通知；失败只进日志——收尾路径不能让
// 一次上报失败，宁可多一条通知也不卡住 Claude Code。
func (s *Service) cancelNotice(ctx context.Context, userID, noticeID, reason string) {
	if err := s.notices.CancelNotification(ctx, userID, noticeID, reason); err != nil {
		s.log.Warn("failed to cancel notice notification", "notice_id", noticeID, "err", err)
	}
}

// claim 认领属主会话的排队指令。认领失败记日志并返回空结果（失败即
// 退回：调用方按“没有指令”继续）；指令队列不可用（nil）同样按空处理。
func (s *Service) claim(ctx context.Context, userID, sessionID, via, hookEventID string) instructions.ClaimResult {
	if s.instructions == nil {
		return instructions.ClaimResult{}
	}
	res, err := s.instructions.ClaimForDelivery(ctx, userID, sessionID, via, hookEventID)
	if err != nil {
		s.log.Warn("failed to claim queued instructions", "session_id", sessionID, "via", via, "err", err)
		return instructions.ClaimResult{}
	}
	return res
}

// patchSession 把状态改动落到会话行上：复用登记行的唯一键，patch 按键
// 翻译成 UPDATE。失败只进日志：状态改动不改“回 200 空回应”的承诺。
// 返回是否成功。
func (s *Service) patchSession(ctx context.Context, sess *model.ClaudeSession, patch model.ClaudeSessionPatch) bool {
	fresh := *sess
	if _, _, err := s.sessions.UpsertClaudeSessionByKey(ctx, &fresh, patch); err != nil {
		s.log.Warn("failed to patch claude session", "session_id", sess.ID, "err", err)
		return false
	}
	return true
}

// runningPatch 续做路径的会话改动：回到 running，追问窗口关闭。
func runningPatch() model.ClaudeSessionPatch {
	return model.ClaudeSessionPatch{
		State:    model.ClaudeSessionStateRunning,
		Followup: model.FollowupClear,
	}
}

// idlePatch 放行路径的会话改动：一轮工作结束且不在追问窗口内（§2.3）。
func idlePatch() model.ClaudeSessionPatch {
	return model.ClaudeSessionPatch{
		State:    model.ClaudeSessionStateIdle,
		Followup: model.FollowupClear,
	}
}

// openWindowPatch 挂起期间的会话改动：会话保持 running，followup_until
// 记挂起结束时刻；到期、指令到达或断开时再改。
func openWindowPatch(until time.Time) model.ClaudeSessionPatch {
	return model.ClaudeSessionPatch{
		State:      model.ClaudeSessionStateRunning,
		Followup:   model.FollowupOpen,
		FollowupAt: until,
	}
}
