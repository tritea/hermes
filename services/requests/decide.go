// decide.go：决策的接受与分发（architecture.md 第 5 节“决策”主流程）。
// 校验属主与状态 → 带条件落库 → 总线发布“请求已决策”，正在等待的
// hook 调用收到事件后重读行、构造回应、写回 Claude Code。
package requests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	"git.podcode.net/podcode/hermes/services"
)

// ErrRequestNotPending 表示请求已经结束，不再接受决策（api.md 第 2 节
// 的 409 request_not_pending）。传输层按这个哨兵错误映射状态码。
var ErrRequestNotPending = errors.New("request not pending")

// ApplyDecision 应用一条用户决策（system-design 2.1）：只有 pending 能
// 接受决策，转换用带状态条件的更新完成，影响行数为 0 就返回冲突。
// via 记决策来源（web | api），api.md 第 7 节的详情形态用它。
func (s *Service) ApplyDecision(ctx context.Context, userID, requestID string, in model.DecisionInput, via string) (*model.Request, error) {
	row, err := s.store.GetRequestByID(ctx, userID, requestID)
	if err != nil {
		return nil, wrapDecisionError(err)
	}
	if row.Status != model.RequestStatusPending {
		return nil, ErrRequestNotPending
	}
	if issues := model.ValidateDecisionForKind(row.Kind, in, row.Content); len(issues) > 0 {
		return nil, services.ValidationError(issues)
	}
	// 票 24：批准证明只验形状（验签在本机代理）；转换前先暂存——持有调用
	// 在转换后的唤醒里读取（先存后转保证可见）。
	if issues := model.ValidateApprovalProof(in.Approval); len(issues) > 0 {
		return nil, services.ValidationError(issues)
	}
	// 票 28：remember_tool 只对远程（agent）会话的 permission allow 有效。
	// 形状（allow + permission）已由 model 校验；来源在这里按会话行背后的
	// 上报 Token 用途判定——本机 hook 会话不能借这个字段在电脑上留下记忆。
	if in.RememberTool {
		view, err := s.store.GetRequestViewByID(ctx, userID, requestID)
		if err != nil {
			return nil, wrapDecisionError(err)
		}
		if view.TokenPurpose != model.APITokenPurposeAgent {
			return nil, services.ValidationError([]model.FieldIssue{{Field: "remember_tool", Rule: "agent_only"}})
		}
	}

	target, err := model.DecisionTargetStatus(row.Kind, in.Type, in.Interrupt)
	if err != nil {
		return nil, services.ValidationError([]model.FieldIssue{{Field: "type", Rule: "oneof"}})
	}
	now := s.clock.Now()
	if in.Approval != nil {
		s.StoreApproval(requestID, *in.Approval, now) // 票 24：先存后转
	}
	if in.RememberTool {
		s.StoreRememberTool(requestID, now) // 票 28：先存后转（不落库）
	}
	patch := model.RequestPatch{
		Status:       target,
		DecidedAt:    &now,
		DecisionType: in.Type,
		DecisionVia:  via,
	}
	if in.Message != nil {
		patch.DecisionMessage = []byte(*in.Message)
	}
	if in.Type == model.DecisionTypeAnswer {
		raw, err := json.Marshal(in.Answers)
		if err != nil {
			return nil, fmt.Errorf("failed to encode answers: %w", err)
		}
		patch.Answers = raw
	}
	ok, err := s.store.TransitionRequest(ctx, userID, requestID, model.RequestStatusPending, patch)
	if err != nil {
		return nil, fmt.Errorf("failed to apply decision: %w", err)
	}
	if !ok {
		// 另一个决策（或本地先处理）抢先：先到先得（票 07 验收清单第 6 条）。
		return nil, ErrRequestNotPending
	}
	// 用户事件流（api.md 第 9 节）：决策落库后写 request.updated，收件箱
	// 把卡片收走。失败只进日志（见 events.go）。
	s.appendRequestEvent(ctx, userID, model.UserEventRequestUpdated, requestID)
	s.bus.Publish(userID, realtime.Event{Type: realtime.EventRequestUpdated, RefID: requestID})
	// 回应状态由持有调用的收尾补写（finishHold 在终态上补一次）：发布
	// 之后它先重读行再补写。这里按 read-after-patch 的次序等它落库——
	// pending 的请求必有进程内持有它的调用，补写在几毫秒内完成；有界
	// 等待兜住调用意外不在的残留（超时按已落库的行如实返回）。
	if reloaded := s.awaitResponseStatus(ctx, userID, requestID); reloaded != nil {
		return reloaded, nil
	}
	row.Status = target
	return row, nil
}

// awaitResponseStatus 等持有调用的收尾把 response_status 补上，返回
// 重读后的行；等待预算内没有等到（调用意外不在）返回 nil，由调用方
// 按转换后的行返回。真实睡眠：等待的是另一个 goroutine 的落库，
// 与业务时钟无关。预算很短：挂起循环经总线同步唤醒，补写在毫秒级。
func (s *Service) awaitResponseStatus(ctx context.Context, userID, requestID string) *model.Request {
	const (
		budget = 250 * time.Millisecond
		step   = 5 * time.Millisecond
	)
	deadline := time.Now().Add(budget)
	for time.Now().Before(deadline) {
		time.Sleep(step)
		reloaded, err := s.store.GetRequestByID(ctx, userID, requestID)
		if err != nil {
			return nil
		}
		if reloaded.ResponseStatus != "" {
			return reloaded
		}
	}
	return nil
}

// wrapDecisionError 把仓储错误映射成业务错误：查不到/非属主 → not_found。
func wrapDecisionError(err error) error {
	if errors.Is(err, model.ErrNotFound) {
		return services.NewError(404, model.CodeNotFound, "资源不存在，或不属于当前用户")
	}
	return err
}

// ExpireForLocalActivity 把一个会话当前挂起的请求标记为对端已处理
// （client_gone）并唤醒它们的挂起循环：同会话下一个入口事件到达，
// 说明之前挂着的请求已在本地处理（spike FINDINGS S1：本地选允许时
// 调用不取消，不依赖断连）。迟到的决策会被带条件转换拒绝。
func (s *Service) ExpireForLocalActivity(ctx context.Context, userID, sessionID string) {
	ids, err := s.store.ExpirePendingBySession(ctx, userID, sessionID, model.RequestStatusClientGone)
	if err != nil {
		s.log.Warn("failed to expire pending requests for local activity", "session_id", sessionID, "err", err)
		return
	}
	for _, id := range ids {
		s.appendRequestEvent(ctx, userID, model.UserEventRequestUpdated, id)
		s.bus.Publish(userID, realtime.Event{Type: realtime.EventRequestUpdated, RefID: id})
	}
}

// MarkAbandonedOnBoot 把遗留的 pending 请求标为 abandoned（system-design
// 3.8 第 3 步）：重启后持有它们的调用已不可能存在。回应记 none。
func (s *Service) MarkAbandonedOnBoot(ctx context.Context) (int64, error) {
	return s.store.AbandonAllPending(ctx, s.clock.Now())
}

// ShedForDisabledUser 停用用户时的挂起收尾（system-design 2.4）：该用户
// 当前 pending 的请求转 abandoned（回应记 client_gone——等待被砍断，空
// 回应只是让 Claude Code 不挂死的收尾），并逐条往总线发布事件唤醒持有
// 它们的调用——挂起循环醒来重读行，按终态回空回应（system-design 2.1
// 的 abandoned 回应表：不带回决定）。
// 转换与发布分开：转换落库成功后发布，跟 userfeed 的协作契约一致
// （先落库后发布，唤醒多余的 ID 无害——醒来重读行为准）。
// 返回被改走的请求数。
func (s *Service) ShedForDisabledUser(ctx context.Context, userID string) (int, error) {
	ids, err := s.store.AbandonPendingOfUser(ctx, userID, s.clock.Now())
	if err != nil {
		return 0, fmt.Errorf("failed to shed holds of user: %w", err)
	}
	for _, id := range ids {
		s.appendRequestEvent(ctx, userID, model.UserEventRequestUpdated, id)
		s.bus.Publish(userID, realtime.Event{Type: realtime.EventRequestUpdated, RefID: id})
	}
	return len(ids), nil
}

// AbandonStaleRequests 把等待窗口已过去超过 olderThan 仍 pending 的请求标为
// abandoned（system-design 2.1：清理任务每分钟检查一次，2 分钟的宽限让持有
// 调用的正常到期转换先走；到期的调用按自己的计时器转 expired/denied_timeout，
// 这里只兜“调用已不在”的残留）。回应记 none。返回受影响的行数。
func (s *Service) AbandonStaleRequests(ctx context.Context, olderThan time.Duration) (int64, error) {
	return s.store.AbandonStalePending(ctx, s.clock.Now(), olderThan)
}
