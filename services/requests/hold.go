// hold.go：挂起的调用。等待三件事中最早的一件：决策到达、到达
// wait_until、对端取消调用（system-design 3.1 第 5 步）。
package requests

import (
	"context"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/realtime"
)

// AwaitInput 是一次挂起等待的全部输入。
type AwaitInput struct {
	UserID          string
	APITokenID      string
	ClaudeSessionID string
	Payload         model.PermissionRequestPayload
	// Challenge 是代理对这次权限请求的签名挑战（票 24，可选）：请求创建
	// 成功后暂存，网页从详情视图读取验签。
	Challenge *AgentChallenge
}

// AwaitResult 是挂起等待的结果：封闭回应与入口记录的 outcome 词汇。
// Request 是终态的请求行：hook 路径只按 Response 写回，权限转发（票 03）
// 还要按行上的原样正文回填 updatedInput。
type AwaitResult struct {
	Response  model.HookResponse
	Outcome   string // model.HookOutcomeHeld | model.HookOutcomeShed
	RequestID string
	Request   *model.Request
	// Approval 是决策附带的批准证明（票 24，可选）：网页（已配对设备）
	// 对挑战签的名，原样透传到 permission.decision 帧——验签在本机代理。
	Approval *model.ApprovalProof
	// RememberTool 是“本对话内不再询问”的决策标记（票 28，可选）：原样
	// 透传到 permission.decision 帧；代理验签通过后写入本会话的内存集合。
	RememberTool bool
}

// holdParams 读属主设置并按 §6 范围收紧：通知延迟与等待窗口按用户设置，
// 超时拒绝的开关与预设附言也来自设置。设置读失败按部署默认值兜底
// （失败即退回：一次上报不能因为读不到设置而失败）。
func (s *Service) holdParams(ctx context.Context, userID string) holdParamsStruct {
	params := holdParamsStruct{
		grace: clampSeconds(s.hooks.GraceSeconds, GraceMinSeconds, GraceMaxSeconds),
		wait:  clampSeconds(s.hooks.WaitSeconds, WaitMinSeconds, WaitMaxSeconds),
	}
	if s.settings == nil {
		return params
	}
	st, err := s.settings.GetSettingsByUserID(ctx, userID)
	if err != nil || st == nil {
		return params
	}
	params.grace = clampSeconds(st.GraceSeconds, GraceMinSeconds, GraceMaxSeconds)
	params.wait = clampSeconds(st.WaitSeconds, WaitMinSeconds, WaitMaxSeconds)
	params.denyOnTimeout = st.DenyOnTimeout
	params.denyMessage = st.DenyMessage
	return params
}

// holdParamsStruct 是一次挂起使用的等待参数。
type holdParamsStruct struct {
	grace         int
	wait          int
	denyOnTimeout bool
	denyMessage   string
}

// clampSeconds 把秒数按 [min,max] 收紧。
func clampSeconds(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

// AwaitPermission 处理一条 PermissionRequest（system-design 3.1）：
// 读设置 → 挂起上限 → 订阅总线 → 创建 pending 请求 → 发布
// request.created → 阻塞等待。超限不创建请求（outcome=shed）。
func (s *Service) AwaitPermission(ctx context.Context, in AwaitInput) (AwaitResult, error) {
	// 已取消的 context：不再创建请求，回空回应（失败即退回）。
	if ctx.Err() != nil {
		return AwaitResult{Response: model.EmptyHookResponse(), Outcome: model.HookOutcomeShed}, nil
	}
	params := s.holdParams(ctx, in.UserID)
	if !s.holds.acquire(in.APITokenID, in.UserID, s.userHoldLimit(ctx, in.UserID)) {
		// 挂起上限（system-design 3.1 第 2 步）：不创建请求，
		// Claude Code 回到本地弹窗，入口记录标 shed。
		return AwaitResult{Response: model.EmptyHookResponse(), Outcome: model.HookOutcomeShed}, nil
	}
	// 订阅与等待窗口的计时器都先于创建：决策的“落库 → 发布”发生在行可
	// 见之后，先订阅保证唤醒事件不会丢（丢事件的兜底是等待窗口计时器）；
	// 计时器同理——待审批的行一落库，等待方（调用方、测试）就可能认定
	// “已在等待”，到期时刻必须从这一刻之前算起，否则以假时钟推进到点的
	// 调用会落空（票 64 验证旁见）。
	sub := s.bus.Subscribe(in.UserID)
	defer sub.Close()
	now := s.clock.Now()
	timer := s.clock.After(time.Duration(params.wait) * time.Second)
	req, err := s.createPendingRequest(ctx, in, params, now)
	if err != nil {
		s.holds.release(in.APITokenID, in.UserID)
		s.log.Error("failed to create pending request", "err", err)
		// 失败即退回：不拖住 Claude Code，回空回应（创建失败没有行，
		// 也就没有入口记录 outcome=held 的请求）。
		return AwaitResult{Response: model.EmptyHookResponse(), Outcome: model.HookOutcomeShed}, nil
	}
	defer s.holds.release(in.APITokenID, in.UserID)
	// 票 24：代理挑战随请求落内存（失败即退回的分支不走这里——没有行）。
	if in.Challenge != nil {
		s.StoreAgentChallenge(req.ID, *in.Challenge, s.clock.Now())
	}
	// 通知出站接缝（system-design 3.1 第 4 步）：not_before = grace_until，
	// 到期时分发器发现请求已不是 pending 就取消这条通知（15 秒宽限）。
	// 入队失败只进日志：一条通知不值得拖住一次上报（失败即退回）。
	if s.notifications != nil {
		graceUntil := now.Add(time.Duration(params.grace) * time.Second)
		if err := s.notifications.EnqueueRequestNotification(ctx, in.UserID, req.ID, graceUntil); err != nil {
			s.log.Warn("failed to enqueue request notification", "request_id", req.ID, "err", err)
		}
		// 临近超时提醒（P2-03）：等待窗口足够长（≥2 分钟）时，在窗口
		// 结束前 60 秒补一条提醒。请求先被处理时分发器会按"已结束"取消；
		// 入队失败只进日志（失败即退回）。
		if params.wait >= nearTimeoutMinWaitSeconds {
			near := now.Add(time.Duration(params.wait)*time.Second - nearTimeoutLeadSeconds*time.Second)
			if err := s.notifications.EnqueueNearTimeoutNotification(ctx, in.UserID, req.ID, near); err != nil {
				s.log.Warn("failed to enqueue near-timeout notification", "request_id", req.ID, "err", err)
			}
		}
	}
	// 用户事件流（api.md 第 9 节）：request.created 让长轮询即时把新卡片
	// 推给正在看收件箱的用户。写入失败只进日志（见 events.go）。
	s.appendRequestEvent(ctx, in.UserID, model.UserEventRequestCreated, req.ID)
	s.bus.Publish(in.UserID, realtime.Event{Type: realtime.EventRequestCreated, RefID: req.ID})
	return s.await(ctx, req, params, sub, timer)
}

// createPendingRequest 构造并落库一条 pending 请求（system-design 3.1
// 第 3 步）：类型按 tool_name 判定，正文按类型收敛，摘要不超过 200 字符，
// 高风险写法只在创建时评估一次。
func (s *Service) createPendingRequest(ctx context.Context, in AwaitInput, params holdParamsStruct, now time.Time) (*model.Request, error) {
	kind := model.RequestKindFromToolName(in.Payload.ToolName)
	content, err := model.BuildRequestContent(kind, in.Payload.ToolInput)
	if err != nil {
		return nil, err
	}
	graceUntil := now.Add(time.Duration(params.grace) * time.Second)
	waitUntil := now.Add(time.Duration(params.wait) * time.Second)
	req := &model.Request{
		ID:              newRequestID(),
		UserID:          in.UserID,
		ClaudeSessionID: in.ClaudeSessionID,
		Kind:            kind,
		Status:          model.RequestStatusPending,
		HookEvent:       model.HookEventPermissionRequest,
		ToolName:        in.Payload.ToolName,
		Summary:         model.BuildRequestSummary(kind, in.Payload.ToolName, in.Payload.ToolInput),
		Content:         content,
		RiskFlags:       model.RequestRiskFlags(in.Payload.ToolName, in.Payload.ToolInput),
		GraceUntil:      &graceUntil,
		WaitUntil:       &waitUntil,
		CreatedAt:       now,
	}
	if err := s.store.CreateRequest(ctx, req); err != nil {
		return nil, err
	}
	return req, nil
}

// newRequestID 生成 UUIDv7；熵不足时退回 v4，不为这个拒绝一次上报。
func newRequestID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}

// awaitOutcome 是挂起循环结束的原因。
type awaitOutcome int

const (
	awaitDecision   awaitOutcome = iota // 总线事件：请求被决策（或标记）了
	awaitExpiry                         // 等待窗口到点
	awaitDisconnect                     // 对端断开（context 取消）
)

// await 是挂起循环：等待三件事中最早的一件。任何唤醒都以重读数据库
// 为准（总线事件只是信号）：行还在 pending 就继续等，否则按行上已
// 记录的状态构造回应——封闭集合由 BuildResponseForRequest 保证。
func (s *Service) await(ctx context.Context, req *model.Request, params holdParamsStruct, sub *realtime.Subscription, timer <-chan time.Time) (AwaitResult, error) {
	// 对端断开后的状态登记不能跟着 context 一起死：转换与回应字段
	// 的落库用不受取消影响的 context（值保留，取消信号只留在 select 里）。
	dbCtx := context.WithoutCancel(ctx)
	for {
		cause := s.waitAny(ctx, timer, sub)
		row, terminal, err := s.resolveOnWakeup(dbCtx, req, params, cause)
		if err != nil {
			return AwaitResult{}, err
		}
		if !terminal {
			continue // 误唤醒（别人的请求被决策了）：继续等
		}
		// 回应能否写出以原始 context 为准：对端已断开就写不出。
		s.dropChallenge(req.ID) // 票 24：请求终态，挑战随之焚毁
		result, err := s.finishHold(dbCtx, ctx.Err() == nil, row)
		if err == nil {
			result.Approval = s.takeApproval(req.ID) // 票 24：单次透传的批准证明
			result.RememberTool = s.takeRememberTool(req.ID)
		}
		return result, err
	}
}

// waitAny 等待总线事件、等待窗口计时器与对端断开三者中最早的一个。
// 订阅贯穿整个挂起期：两次唤醒之间到达的事件留在通道里，不会被丢。
func (s *Service) waitAny(ctx context.Context, timer <-chan time.Time, sub *realtime.Subscription) awaitOutcome {
	select {
	case <-timer:
		return awaitExpiry
	case <-ctx.Done():
		return awaitDisconnect
	case ev := <-sub.C:
		_ = ev // 信号而已：resolveOnWakeup 重读数据库分派
		return awaitDecision
	}
}

// resolveOnWakeup 把一次唤醒落到权威状态上：重读请求行，行还在 pending
// 就按唤醒原因转换状态（到期转换 / 断开转换；决策唤醒不转换），转换
// 输了说明决策抢了先，重读后按赢家状态收尾。
func (s *Service) resolveOnWakeup(ctx context.Context, req *model.Request, params holdParamsStruct, cause awaitOutcome) (*model.Request, bool, error) {
	row, err := s.store.GetRequestByID(ctx, req.UserID, req.ID)
	if err != nil {
		return nil, false, err
	}
	if model.IsRequestTerminal(row.Status) {
		return row, true, nil // 决策已落库（或已被别的路径收尾）：直接收尾
	}
	if cause == awaitDecision {
		// 决策事件但行还在 pending：决策还没落库（事件先于提交完成），
		// 继续等下一轮——决策路径的发布在落库之后，这只是竞态窗口的
		// 一小段；等待窗口计时器是兜底。
		return row, false, nil
	}
	now := s.clock.Now()
	switch cause {
	case awaitExpiry:
		target := model.TimeoutTargetStatus(params.denyOnTimeout)
		patch := model.RequestPatch{Status: target, RespondedAt: &now, ResponseStatus: model.ResponseStatusSent}
		if target == model.RequestStatusDeniedTimeout {
			// 超时拒绝：按用户预设的附言构造拒绝，via 记 system
			// （system-design 2.1 的回应表）。
			patch.DecidedAt = &now
			patch.DecisionType = model.DecisionTypeDeny
			patch.DecisionVia = model.DecisionViaSystem
			patch.DecisionMessage = []byte(params.denyMessage)
		}
		ok, err := s.store.TransitionRequest(ctx, row.UserID, row.ID, model.RequestStatusPending, patch)
		if err != nil {
			return nil, false, err
		}
		if ok {
			return s.finishTransition(ctx, req)
		}
	case awaitDisconnect:
		ok, err := s.store.TransitionRequest(ctx, row.UserID, row.ID, model.RequestStatusPending, model.RequestPatch{
			Status:         model.RequestStatusClientGone,
			RespondedAt:    &now,
			ResponseStatus: model.ResponseStatusClientGone,
		})
		if err != nil {
			return nil, false, err
		}
		if ok {
			return s.finishTransition(ctx, req)
		}
	}
	// 转换没赢：决策抢先落库了。重读并按赢家状态收尾。
	return s.reloadRow(ctx, req)
}

// finishTransition 重读转换后的请求行并写 request.updated：卡片按非
// pending 收走（收件箱与详情页都以此为准）。
func (s *Service) finishTransition(ctx context.Context, req *model.Request) (*model.Request, bool, error) {
	row, _, err := s.reloadRow(ctx, req)
	if err != nil {
		return nil, false, err
	}
	s.appendRequestEvent(ctx, row.UserID, model.UserEventRequestUpdated, row.ID)
	return row, true, nil
}

// reloadRow 重读请求行：状态转换落库后的字段以行为准（回应构造读它）。
func (s *Service) reloadRow(ctx context.Context, req *model.Request) (*model.Request, bool, error) {
	row, err := s.store.GetRequestByID(ctx, req.UserID, req.ID)
	if err != nil {
		return nil, false, err
	}
	return row, true, nil
}

// finishHold 构造终态回应并如实记录回应写出状态：sent 只在回应确实会
// 被写回时记（对端断开的写是无意义的，记 client_gone；abandoned 没有
// 调用可回应，由启动接缝记 none）。状态转换不再可变，只有回应字段
// 允许在终态上补写一次。
// delivered 报告原始 context 是否还活着（活着 = 回应会真的写到连接上）。
func (s *Service) finishHold(ctx context.Context, delivered bool, row *model.Request) (AwaitResult, error) {
	responseStatus := model.ResponseStatusSent
	if !delivered {
		responseStatus = model.ResponseStatusClientGone
	}
	if row.ResponseStatus == "" {
		// 还没人记录回应状态（决策路径不写它）：终态上补写一次。
		now := s.clock.Now()
		ok, err := s.store.TransitionRequest(ctx, row.UserID, row.ID, row.Status, model.RequestPatch{
			RespondedAt:    &now,
			ResponseStatus: responseStatus,
		})
		if err != nil {
			return AwaitResult{}, err
		}
		if !ok {
			s.log.Warn("response status patch missed", "request_id", row.ID)
		}
	}
	resp, err := model.BuildResponseForRequest(*row)
	if err != nil {
		// 封闭集合保证这里不会发生；真发生了就回空回应（失败即退回），
		// 绝不编出 allow。
		s.log.Error("failed to build hook response", "request_id", row.ID, "status", row.Status, "err", err)
		return AwaitResult{Response: model.EmptyHookResponse(), Outcome: model.HookOutcomeHeld, RequestID: row.ID, Request: row}, nil
	}
	return AwaitResult{Response: resp, Outcome: model.HookOutcomeHeld, RequestID: row.ID, Request: row}, nil
}
