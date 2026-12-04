// stop.go：HandleStop——§3.3 决策树的落地与追问窗口的挂起循环。
package turns

import (
	"context"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services/instructions"
	"git.podcode.net/podcode/hermes/services/notices"
)

// StopInput 是一次 Stop 上报交给服务的全部信息：登记后的会话行（含唯一键，
// 状态改动按它写回）、解码后的载荷与入口记录 ID（指令的 delivered_event_id
// 记它——送达记录显示是哪次事件带走的）。
type StopInput struct {
	UserID      string
	Session     model.ClaudeSession
	Payload     model.StopPayload
	HookEventID string
}

// StopResult 是决策树的分派结果：封闭回应与入口记录的 outcome 词汇
// （held：这次调用被追问窗口挂起；passed：立即放行）。
type StopResult struct {
	Response model.HookResponse
	Outcome  string
}

// HandleStop 处理一轮工作结束（system-design 3.3，从上到下）：
//  1. 队列里有指令（任何 Stop）：认领（via=turn_end）并带指令续做，
//     不开追问窗口；会话回到 running。
//  2. stop_hook_active 为真且队列空：回空回应，不开窗口、不发提醒
//     （这次结束紧接在带指令续做之后，spike FINDINGS S5）。
//  3. 在电脑前或后台任务未完：回空回应，不发提醒；会话置 idle。
//  4. 其它：创建 turn_finished 提醒（带最后一条回复）并开追问窗口，
//     挂起这次调用等待指令到达或窗口结束。
//
// 任何环节失败都不改变“回 200 空回应”的承诺：失败即退回（architecture.md
// 第 1 节），并尽量把会话停在 idle（一轮工作结束且不在追问窗口内）。
func (s *Service) HandleStop(ctx context.Context, in StopInput) (StopResult, error) {
	params := s.paramsFor(ctx, in.UserID)
	// 第 1 步的认领覆盖 stop_hook_active 与普通 Stop 两种情形：决策树
	// 的前两支合并为“认领到指令就续做”。认领失败按空队列继续（失败即
	// 退回：降级为放行，绝不让 Claude Code 卡在结束上）。
	claimed := s.claim(ctx, in.UserID, in.Session.ID, model.InstructionDeliveredViaTurnEnd, in.HookEventID)
	if claimed.Context != "" {
		s.patchSession(ctx, &in.Session, runningPatch())
		return StopResult{Response: model.BlockHookResponse(claimed.Context), Outcome: model.HookOutcomeHeld}, nil
	}
	if in.Payload.StopHookActive {
		// 续做后的结束：不再开窗口、不发提醒（票 11 验收清单第 3 条）。
		s.patchSession(ctx, &in.Session, idlePatch())
		return StopResult{Response: model.EmptyHookResponse(), Outcome: model.HookOutcomePassed}, nil
	}
	if model.ClaudeSessionPresent(in.Session.LastLocalPromptAt, s.clock.Now(), params.presence) || in.Payload.BackgroundBusy() {
		// 在电脑前，或只是暂停等后台任务：直接放行，不发提醒。
		s.patchSession(ctx, &in.Session, idlePatch())
		return StopResult{Response: model.EmptyHookResponse(), Outcome: model.HookOutcomePassed}, nil
	}
	// 第 4 步：创建提醒。创建失败降级为放行（失败即退回）。
	if _, err := s.notices.CreateTurnFinished(ctx, notices.TurnFinishedInput{
		UserID:               in.UserID,
		ClaudeSessionID:      in.Session.ID,
		ProjectName:          in.Session.ProjectName,
		LastAssistantMessage: in.Payload.LastAssistantMessage,
	}); err != nil {
		s.log.Warn("failed to create turn-finished notice", "session_id", in.Session.ID, "err", err)
		s.patchSession(ctx, &in.Session, idlePatch())
		return StopResult{Response: model.EmptyHookResponse(), Outcome: model.HookOutcomePassed}, nil
	}
	return s.holdFollowup(ctx, in, params)
}

// holdFollowup 开追问窗口并挂起这次调用（system-design 3.3 其它分支）：
// 等待三件事中最早的一件——指令到达（认领 via=followup 并续做）、窗口
// 结束、对端断开。窗口参数为 0（用户把 followup_seconds 配成 0）或总线
// 不可用时降级为不挂起：直接放行，窗口不开启。
func (s *Service) holdFollowup(ctx context.Context, in StopInput, params turnParams) (StopResult, error) {
	if params.followup <= 0 || s.bus == nil {
		s.patchSession(ctx, &in.Session, idlePatch())
		return StopResult{Response: model.EmptyHookResponse(), Outcome: model.HookOutcomePassed}, nil
	}
	now := s.clock.Now()
	// 状态登记不能跟着请求 context 一起死：对端在开窗的写库途中断开时
	// （票 16 之前 TestFollowupWindowCtxCancel 的确定性缺陷：UPDATE 已
	// 提交、收尾重读被取消，窗口留在行上没人收），登记用不受取消影响的
	// context；取消信号只留在下面的 select 里。
	dbCtx := context.WithoutCancel(ctx)
	// 开窗：followup_until = now + followup_seconds。窗口期间会话保持
	// running——§2.3 的 idle 定义是“一轮工作结束且不在追问窗口内”，
	// 窗口结束（或断开）时由本循环落回 idle。
	until := now.Add(params.followup)
	if !s.patchSession(dbCtx, &in.Session, openWindowPatch(until)) {
		// 开窗失败：放行，不开窗口（失败即退回）。
		return StopResult{Response: model.EmptyHookResponse(), Outcome: model.HookOutcomePassed}, nil
	}
	// 订阅先于计时：指令“落库 → 发布总线”发生在行可见之后，先订阅保证
	// 唤醒事件不会丢（丢事件的兜底是窗口计时器）。
	sub := s.bus.Subscribe(in.UserID)
	defer sub.Close()
	timer := s.clock.After(params.followup)
	for {
		select {
		case <-timer:
			// 窗口结束，没有指令：回空回应，会话落回 idle。
			s.patchSession(dbCtx, &in.Session, idlePatch())
			return StopResult{Response: model.EmptyHookResponse(), Outcome: model.HookOutcomeHeld}, nil
		case <-ctx.Done():
			// 对端断开（Claude Code 超时或退出）：窗口随之结束，回空
			// 回应（写不写出都一样），会话落回 idle。
			s.patchSession(dbCtx, &in.Session, idlePatch())
			return StopResult{Response: model.EmptyHookResponse(), Outcome: model.HookOutcomeHeld}, nil
		case <-sub.C:
			// 任何总线事件都可能是本会话的指令到达：认领（via=followup）
			// 以数据库为准，认领不到（别人的指令、误唤醒）就继续等。
			claimed := s.claim(dbCtx, in.UserID, in.Session.ID, model.InstructionDeliveredViaFollowup, in.HookEventID)
			if claimed.Context == "" {
				continue
			}
			// 指令已认领：关窗、会话回到 running，带指令续做。
			s.patchSession(dbCtx, &in.Session, runningPatch())
			return StopResult{Response: model.BlockHookResponse(claimed.Context), Outcome: model.HookOutcomeHeld}, nil
		}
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
// 返回是否成功，供开窗失败时降级判断。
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

// openWindowPatch 开追问窗口的会话改动：窗口期间会话保持 running
// （§2.3 的 idle 是“不在追问窗口内”），到期或指令到达时再改。
func openWindowPatch(until time.Time) model.ClaudeSessionPatch {
	return model.ClaudeSessionPatch{
		State:      model.ClaudeSessionStateRunning,
		Followup:   model.FollowupOpen,
		FollowupAt: until,
	}
}
