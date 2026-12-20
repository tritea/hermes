package ingest

import (
	"context"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	"git.podcode.net/podcode/hermes/services/notices"
	"git.podcode.net/podcode/hermes/services/requests"
	"git.podcode.net/podcode/hermes/services/turns"
)

// Input 是一次 hook 上报交给服务的全部信息：路径段、原始载荷与鉴权通过
// 的 Token。请求 ID 来自传输层的中间件，进入口记录。
type Input struct {
	EventPath string // URL 的 {event} 段
	Body      []byte // Claude Code 传给 hook 的原始 JSON
	Token     model.APIToken
	RequestID string
}

// Ingest 处理一次上报：路径决定事件 → 解码 → 登记会话 → 写入口记录 →
// 返回封闭回应。返回值永远是一个合法回应（本票只有空回应），第二个值是
// 落库的入口记录；error 只在防御性兜底路径上出现，调用方对它也回空回应。
//
// 结果与入口记录的对应关系（api.md 第 4 节、system-design 1.2、ADR-0007）：
//   - 四个核心事件、Token 接入了该事件、载荷可用：登记会话，outcome=passed
//     （Stop 的值守分支记 held）；
//   - 四个核心事件、Token 未接入：只回空回应，不登记会话，outcome=unhandled；
//   - 四个核心事件、载荷无法处理（畸形 JSON、缺 session_id）：不登记会话，
//     outcome=failed；
//   - 两个附加提醒事件（stop-failure、notification，票 P2-02）：不在 Token
//     的 event_policy 里，接不接入由生成的 hook 配置决定；本机发来了就处理；
//   - 其它事件（PreToolUse、SessionStart…）：只回空回应，不登记会话，
//     outcome=unhandled。
func (s *Service) Ingest(ctx context.Context, in Input) (model.HookResponse, model.HookEvent, error) {
	start := s.clock.Now()
	eventName, known := model.HookEventFromPath(in.EventPath)
	if !known {
		return s.finish(ctx, in, in.EventPath, model.HookOutcomeUnhandled, "", start, model.EmptyHookResponse())
	}
	// 事件接入策略（ADR-0007）只覆盖四个核心事件：这条 Token 没接入的
	// 事件一律回空丢回本机，只记一条 unhandled 入口记录——不登记会话、
	// 不建请求/提醒、不存储。附加提醒事件不在 event_policy 的封闭键里
	// （票 P2-02）：接不接入由生成的 hook 配置决定（页面勾选后才写进本机
	// 设置），本机发来了就处理。
	policy := in.Token.Policy()
	if !policy.EventPolicy[in.EventPath] && !model.IsReminderHookEvent(eventName) {
		s.log.Info("hook event not connected for token",
			"event", in.EventPath, "token_id", in.Token.ID)
		return s.finish(ctx, in, eventName, model.HookOutcomeUnhandled, "", start, model.EmptyHookResponse())
	}
	// Notification 只处理 permission_prompt 一种类型（票 P2-02）：其它类型
	// 与畸形载荷按未知事件回空丢回本机（现状不变：不登记会话，记 unhandled）。
	if eventName == model.HookEventNotification {
		payload, err := model.DecodeNotification(in.Body)
		if err != nil || payload.NotificationType != model.NotificationTypePermissionPrompt {
			return s.finish(ctx, in, eventName, model.HookOutcomeUnhandled, "", start, model.EmptyHookResponse())
		}
	}
	fresh, patch, err := planSession(eventName, in, start)
	if err != nil {
		return s.finish(ctx, in, eventName, model.HookOutcomeFailed, "", start, model.EmptyHookResponse())
	}
	sess, prior, created := s.registerSession(ctx, in, fresh, patch)
	s.triggerFollow(ctx, in, eventName, sess)
	s.publishSessionUpdated(ctx, in, sess, prior, created)
	// 本机确认提醒（票 P2-02）在“本地先处理判定”之前分派：pending 请求
	// 存在恰好说明 PermissionRequest 已经接住了这次确认，去重查询必须
	// 赶在过期之前看（S1 的过期会把同会话还挂着的请求标成已在本地处理）。
	if eventName == model.HookEventNotification && s.notices != nil && sess != nil {
		return s.notifyPermissionPrompt(ctx, in, sess, start)
	}
	// 本地先处理判定（spike FINDINGS S1）：同会话的下一个入口事件到达，
	// 之前挂着的请求一律视为已在本地处理——不依赖对端取消调用。
	if s.requests != nil && sess != nil {
		s.requests.ExpireForLocalActivity(ctx, in.Token.UserID, sess.ID)
	}
	// 需要等待远程答复的路径：创建请求并挂起本次调用（票 07）。
	// 会话登记失败的（sess 为 nil）按降级处理：立即回空回应。
	if eventName == model.HookEventPermissionRequest && s.requests != nil && sess != nil {
		return s.holdPermissionRequest(ctx, in, sess.ID, start)
	}
	// 本地提交提示词：带上排队指令或回空回应（票 10，system-design 3.4）。
	// 会话登记失败（sess 为 nil）或指令队列不可用（nil）按降级处理：
	// 立即回空回应。
	if eventName == model.HookEventUserPromptSubmit && s.instructions != nil && sess != nil {
		return s.deliverQueuedInstructions(ctx, in, sess.ID, start)
	}
	// 一轮工作结束（票 11，system-design 3.3）：按决策树分派，需要时把
	// 这次调用多挂一个追问窗口。会话登记失败（sess 为 nil）或编排不可用
	// （nil）按降级处理：立即回空回应。
	if eventName == model.HookEventStop && s.turns != nil && sess != nil {
		return s.handleStop(ctx, in, sess, start, policy)
	}
	// 一轮工作异常结束（票 P2-02）：只提醒、不决策——StopFailure 不能续做，
	// 没有挂起与指令认领的分支；值守开关对它没有意义，任何取值都立即
	// 回空回应。会话登记失败或提醒不可用（nil）按降级处理：立即回空回应。
	if eventName == model.HookEventStopFailure && s.notices != nil && sess != nil {
		return s.handleStopFailure(ctx, in, sess, start)
	}
	return s.finish(ctx, in, eventName, model.HookOutcomePassed, sessionIDOf(sess), start, model.EmptyHookResponse())
}

// sessionIDOf 取会话行的 ID；登记失败时 sess 为 nil，入口记录里没有会话 ID。
func sessionIDOf(sess *model.ClaudeSession) string {
	if sess == nil {
		return ""
	}
	return sess.ID
}

// handleStop 处理一轮工作结束（ADR-0007、ADR-0009）：把登记后的会话行、
// 载荷与 Token 值守策略交给 turns 编排。入口记录在挂起前先落库
// （outcome=received），挂起中的 Stop 立刻出现在时间线；调用结束后补上
// 最终 outcome 与延迟。编排返回错误按降级收尾：回空回应（失败即退回）。
// eventID 先生成：turn_end 与 followup 送达的 delivered_event_id 记它。
func (s *Service) handleStop(ctx context.Context, in Input, sess *model.ClaudeSession, start time.Time, policy model.APITokenPolicy) (model.HookResponse, model.HookEvent, error) {
	payload, err := model.DecodeStop(in.Body)
	if err != nil {
		return s.finish(ctx, in, model.HookEventStop, model.HookOutcomeFailed, sess.ID, start, model.EmptyHookResponse())
	}
	// eventID 先生成一次，入口记录与指令送达共用：delivered_event_id 记
	// 这次入口记录的 ID（api.md 第 8 节），与 prompt_submit 送达同款。
	eventID := newID()
	prewritten := s.prewriteHookEvent(ctx, in, eventID, model.HookEventStop, sess.ID, start)
	res, err := s.turns.HandleStop(ctx, turns.StopInput{
		UserID:      in.Token.UserID,
		Session:     *sess,
		Payload:     payload,
		HookEventID: eventID,
		Policy:      policy,
	})
	outcome := res.Outcome
	resp := res.Response
	if err != nil {
		s.log.Error("turn coordination failed", "session_id", sess.ID, "err", err)
		outcome = model.HookOutcomePassed
		resp = model.EmptyHookResponse()
	}
	if outcome == "" {
		outcome = model.HookOutcomePassed
	}
	// 对端可能在挂起途中断开（hook 超时/退出）：最终结果仍要落库，否则
	// 时间线会永远停在 received。收尾用不受取消影响的 context。
	return s.finalizeHookEvent(context.WithoutCancel(ctx), in, eventID, model.HookEventStop, outcome, sess.ID, start, resp, prewritten)
}

// prewriteHookEvent 在可能长时间挂起的处理开始前先落入口记录：时间线在
// 等待期间就能看到这次事件（ADR-0009）。预写失败只进日志，结束后退回
// 一次性写入（finalizeHookEvent 的 prewritten=false 分支）。
func (s *Service) prewriteHookEvent(ctx context.Context, in Input, eventID, eventName, sessionID string, start time.Time) bool {
	rec := model.HookEvent{
		ID:              eventID,
		UserID:          in.Token.UserID,
		APITokenID:      in.Token.ID,
		ClaudeSessionID: sessionID,
		Event:           eventName,
		Outcome:         model.HookOutcomeReceived,
		HTTPStatus:      200,
		LatencyMs:       0,
		RequestID:       in.RequestID,
		CreatedAt:       start,
	}
	if err := s.events.CreateHookEvent(ctx, &rec); err != nil {
		s.log.Warn("failed to prewrite hook event",
			"event", eventName, "outcome", model.HookOutcomeReceived, "token_id", in.Token.ID, "err", err)
		return false
	}
	return true
}

// finalizeHookEvent 补上最终处理结果与延迟。预写成功时更新原行（行不在
// 就退回插入）；预写失败时一次性插入（与 finish 同形态，但时间保持
// 请求到达时刻）。
func (s *Service) finalizeHookEvent(ctx context.Context, in Input, eventID, eventName, outcome, sessionID string, start time.Time, resp model.HookResponse, prewritten bool) (model.HookResponse, model.HookEvent, error) {
	now := s.clock.Now()
	rec := model.HookEvent{
		ID:              eventID,
		UserID:          in.Token.UserID,
		APITokenID:      in.Token.ID,
		ClaudeSessionID: sessionID,
		Event:           eventName,
		Outcome:         outcome,
		HTTPStatus:      200, // hook 回应的处理成功一律 200（api.md 第 4 节）
		LatencyMs:       int(now.Sub(start).Milliseconds()),
		RequestID:       in.RequestID,
		CreatedAt:       start,
	}
	if prewritten {
		ok, err := s.events.FinalizeHookEvent(ctx, &rec)
		if err != nil {
			s.log.Warn("failed to finalize hook event",
				"event", eventName, "outcome", outcome, "token_id", in.Token.ID, "err", err)
			return resp, rec, nil
		}
		if ok {
			return resp, rec, nil
		}
		// 预写的行不在了（清理或并发异常）：退回插入，别让这次事件消失。
	}
	if err := s.events.CreateHookEvent(ctx, &rec); err != nil {
		s.log.Warn("failed to record hook event",
			"event", eventName, "outcome", outcome, "token_id", in.Token.ID, "err", err)
	}
	return resp, rec, nil
}

// handleStopFailure 处理一轮异常结束（票 P2-02）：建 turn_failed 提醒并
// 立即入队通知，入口记录记 passed。提醒创建失败降级为放行（失败即退回）：
// 一次上报不能因为提醒而失败，宁可不提醒也不拖住 Claude Code。
// 载荷无法处理按 failed 记入口（会话已按 idle 登记，不改回来）。
func (s *Service) handleStopFailure(ctx context.Context, in Input, sess *model.ClaudeSession, start time.Time) (model.HookResponse, model.HookEvent, error) {
	payload, err := model.DecodeStopFailure(in.Body)
	if err != nil {
		return s.finish(ctx, in, model.HookEventStopFailure, model.HookOutcomeFailed, sess.ID, start, model.EmptyHookResponse())
	}
	if _, err := s.notices.CreateTurnFailed(ctx, notices.TurnFailedInput{
		UserID:               in.Token.UserID,
		ClaudeSessionID:      sess.ID,
		Session:              *sess,
		Error:                payload.Error,
		LastAssistantMessage: payload.LastAssistantMessage,
	}); err != nil {
		s.log.Warn("failed to create turn-failed notice", "session_id", sess.ID, "err", err)
	}
	return s.finish(ctx, in, model.HookEventStopFailure, model.HookOutcomePassed, sess.ID, start, model.EmptyHookResponse())
}

// notifyPermissionPrompt 处理本机确认提醒（票 P2-02）：该会话已有 pending
// 请求就是 PermissionRequest 已经接住了这次确认，提醒域按 pending 去重；
// 没有才建 permission_prompt_seen 提醒并立即入队通知。去重与创建失败都
// 降级为放行（失败即退回）：回空回应让本机弹窗走它本来的流程。
func (s *Service) notifyPermissionPrompt(ctx context.Context, in Input, sess *model.ClaudeSession, start time.Time) (model.HookResponse, model.HookEvent, error) {
	created, err := s.notices.NotifyPermissionPromptSeen(ctx, notices.PermissionPromptSeenInput{
		UserID:          in.Token.UserID,
		ClaudeSessionID: sess.ID,
		Session:         *sess,
	})
	if err != nil {
		s.log.Warn("failed to create permission-prompt-seen notice", "session_id", sess.ID, "err", err)
	}
	outcome := model.HookOutcomePassed
	if created == nil && err == nil {
		s.log.Info("permission prompt notification deduplicated by pending request",
			"session_id", sess.ID, "token_id", in.Token.ID)
	}
	return s.finish(ctx, in, model.HookEventNotification, outcome, sess.ID, start, model.EmptyHookResponse())
}

// deliverQueuedInstructions 处理本地提交提示词的送达（system-design 3.4）：
// 原子认领该会话排队中的指令（FIFO，总长不超过上限，放不下的留到下次），
// 有就把合并文本（服务端加的固定说明加指令正文）作为 additionalContext
// 带上，没有就回空回应。立即返回，不做任何等待。认领失败不改变
// “回 200”的承诺：降级为空回应（失败即退回，architecture.md 第 1 节）。
// delivered_event_id 记这次入口记录的 ID——送达记录显示是哪次事件带走的。
func (s *Service) deliverQueuedInstructions(ctx context.Context, in Input, sessionID string, start time.Time) (model.HookResponse, model.HookEvent, error) {
	eventID := newID() // 这次入口记录的 ID：先生成，送达记录里存它
	resp := model.EmptyHookResponse()
	claimed, err := s.instructions.ClaimForPromptSubmit(ctx, in.Token.UserID, sessionID, eventID)
	if err != nil {
		s.log.Warn("failed to claim queued instructions", "session_id", sessionID, "err", err)
	} else if claimed.Context != "" {
		resp = model.AdditionalContextHookResponse(claimed.Context)
	}
	return s.finishWithEventID(ctx, in, model.HookEventUserPromptSubmit, model.HookOutcomePassed, sessionID, start, resp, eventID)
}

// holdPermissionRequest 创建请求并挂起这次调用：入口记录按结果记 held 或
// shed，回应是协调服务构造的封闭回应（允许、拒绝、空回应……）。等待在
// 这里阻塞，HTTP 处理器一直不返回——挂起的调用（GLOSSARY）。
func (s *Service) holdPermissionRequest(ctx context.Context, in Input, sessionID string, start time.Time) (model.HookResponse, model.HookEvent, error) {
	payload, err := model.DecodePermissionRequest(in.Body)
	if err != nil {
		return s.finish(ctx, in, model.HookEventPermissionRequest, model.HookOutcomeFailed, sessionID, start, model.EmptyHookResponse())
	}
	res, err := s.requests.AwaitPermission(ctx, requests.AwaitInput{
		UserID:          in.Token.UserID,
		APITokenID:      in.Token.ID,
		ClaudeSessionID: sessionID,
		Payload:         payload,
	})
	if err != nil {
		// 协调服务不返回业务错误；真发生了就回空回应（失败即退回）。
		s.log.Error("request coordination failed", "session_id", sessionID, "err", err)
		return s.finish(ctx, in, model.HookEventPermissionRequest, model.HookOutcomeFailed, sessionID, start, model.EmptyHookResponse())
	}
	outcome := res.Outcome
	if outcome == "" {
		outcome = model.HookOutcomeHeld
	}
	return s.finish(ctx, in, model.HookEventPermissionRequest, outcome, sessionID, start, res.Response)
}

// finish 组装入口记录、落库并返回回应。记录写失败只进日志：一次本已
// 合法的上报不能因为审计记录而失败。
func (s *Service) finish(ctx context.Context, in Input, eventName, outcome, sessionID string, start time.Time, resp model.HookResponse) (model.HookResponse, model.HookEvent, error) {
	return s.finishWithEventID(ctx, in, eventName, outcome, sessionID, start, resp, newID())
}

// finishWithEventID 是 finish 的完整形态：eventID 由调用方给（送达点先
// 生成入口记录的 ID，把它写进指令的 delivered_event_id，api.md 第 8 节），
// 其余入口路径自动生成。
func (s *Service) finishWithEventID(ctx context.Context, in Input, eventName, outcome, sessionID string, start time.Time, resp model.HookResponse, eventID string) (model.HookResponse, model.HookEvent, error) {
	now := s.clock.Now()
	rec := model.HookEvent{
		ID:              eventID,
		UserID:          in.Token.UserID,
		APITokenID:      in.Token.ID,
		ClaudeSessionID: sessionID,
		Event:           eventName,
		Outcome:         outcome,
		HTTPStatus:      200, // hook 回应的处理成功一律 200（api.md 第 4 节）
		LatencyMs:       int(now.Sub(start).Milliseconds()),
		RequestID:       in.RequestID,
		CreatedAt:       now,
	}
	if err := s.events.CreateHookEvent(ctx, &rec); err != nil {
		s.log.Warn("failed to record hook event",
			"event", eventName, "outcome", outcome, "token_id", in.Token.ID, "err", err)
	}
	return resp, rec, nil
}

// registerSession 登记会话：唯一键复用既有行，首见插入新行。失败只进日志
// 并返回 nil（入口记录里没有会话 ID），上报本身照常放行。票 68 审查第 14
// 条：返回 prior 行（新建时 nil）与 created 标记，供 session.updated 事件
// 判断"是否需要发"。
func (s *Service) registerSession(ctx context.Context, in Input, fresh *model.ClaudeSession, patch model.ClaudeSessionPatch) (*model.ClaudeSession, *model.ClaudeSession, bool) {
	// 先读 prior 行（可能不存在 → 新建）。查询失败不影响主路径。
	var prior *model.ClaudeSession
	if p, err := s.sessions.GetClaudeSessionByKey(ctx, fresh.UserID, fresh.APITokenID, fresh.SessionKey, fresh.AgentID); err == nil {
		prior = p
	}
	row, created, err := s.sessions.UpsertClaudeSessionByKey(ctx, fresh, patch)
	if err != nil {
		s.log.Warn("failed to register claude session",
			"session_key", fresh.SessionKey, "agent_id", fresh.AgentID,
			"token_id", in.Token.ID, "err", err)
		return nil, nil, false
	}
	return row, prior, created
}

// publishSessionUpdated 在会话行被新建或其对外状态（running/waiting/idle/
// ended）或 last_event_at 发生变化时，为该属主发一条 session.updated 用户
// 事件（票 68 审查第 14 条）。同一个上报只发一条；feed/Bus 缺省（最小装配）
// 不发；事件追加失败只记日志、不回滚已落库的会话行。不在事务里调 Feed.Append
// ——hook 路径没有外层事务，Append 自己开事务、提交后自动唤醒等待者。
func (s *Service) publishSessionUpdated(ctx context.Context, in Input, sess *model.ClaudeSession, prior *model.ClaudeSession, created bool) {
	if s.feed == nil || sess == nil {
		return
	}
	// 判定是否需要发：新建 → 发；已存在 → 看 state 或 last_event_at 是否变了。
	changed := created
	if !created && prior != nil {
		if prior.State != sess.State {
			changed = true
		}
		priorAt, sessAt := prior.LastEventAt, sess.LastEventAt
		if (priorAt == nil) != (sessAt == nil) {
			changed = true
		} else if priorAt != nil && sessAt != nil && !priorAt.Equal(*sessAt) {
			changed = true
		}
	}
	if !changed {
		return
	}
	payload := sessionUpdatedPayload(sess)
	if _, err := s.feed.Append(ctx, in.Token.UserID, model.UserEventSessionUpdated,
		sess.ID, payload); err != nil {
		s.log.Warn("failed to append session.updated event",
			"user_id", in.Token.UserID, "session_id", sess.ID, "err", err)
		return
	}
	if s.bus != nil {
		s.bus.Publish(in.Token.UserID, realtime.Event{
			Type:    string(model.UserEventSessionUpdated),
			RefID:   sess.ID,
			Payload: payload,
		})
	}
}

// sessionUpdatedPayload 拼会话摘要视图（与 transports/http 的 sessionView
// 尽量一致：ingest 没有 Token 名与 pending 计数，缺省跳过）。只放摘要，
// 不含加密字段（services/userfeed 的 payload 契约）。
func sessionUpdatedPayload(sess *model.ClaudeSession) map[string]any {
	ref := model.SessionRefOf(*sess)
	source := "hook"
	out := map[string]any{
		"id":           sess.ID,
		"state":        sess.State,
		"source":       source,
		"session_key":  sess.SessionKey,
		"title":        sess.Title,
		"project_name": sess.ProjectName,
		"cwd":          sess.CWD,
		"model":        sess.Model,
		"effort":       sess.Effort,
		"created_at":   sess.CreatedAt.UTC().Format(time.RFC3339),
		"display_name": ref.DisplayName,
		"short_key":    ref.ShortKey,
		"sub_agent":    ref.SubAgent,
	}
	if sess.LastEventAt != nil {
		out["last_event_at"] = sess.LastEventAt.UTC().Format(time.RFC3339)
	}
	return out
}

// isFollowTriggerEvent 报告事件是否是自动跟随的四个核心事件（票 66 方案 E）：
// 两个附加提醒事件不触发。
func isFollowTriggerEvent(eventName string) bool {
	switch eventName {
	case model.HookEventUserPromptSubmit, model.HookEventPermissionRequest,
		model.HookEventStop, model.HookEventSessionEnd:
		return true
	}
	return false
}

// followTriggerTimeout 是自动跟随触发的独立上限：触发在独立协程里执行，
// 脱离请求的取消信号，最多占用这么久。
const followTriggerTimeout = 5 * time.Second

// triggerFollow 在会话登记成功之后通知只读跟随接缝（票 66 方案 E，契约
// §1.5）：只在四个核心事件、会话行有 cwd 时调用。触发在独立协程里异步
// 执行，用 context.WithoutCancel 保留请求 ctx 的值但不随请求取消，再带
// 独立的短超时；不阻塞、不影响上报的回应。实现方不返回错误，恐慌只记日志
// （失败即退回）。
func (s *Service) triggerFollow(ctx context.Context, in Input, eventName string, sess *model.ClaudeSession) {
	if s.followTrigger == nil || sess == nil || sess.CWD == "" || !isFollowTriggerEvent(eventName) {
		return
	}
	trigger := s.followTrigger
	userID, hookTokenID := in.Token.UserID, in.Token.ID
	localRowID, sessionKey, cwd := sess.ID, sess.SessionKey, sess.CWD
	triggerCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), followTriggerTimeout)
	go func() {
		defer cancel()
		defer func() {
			if r := recover(); r != nil {
				s.log.Error("follow trigger panicked",
					"event", eventName, "session_id", localRowID, "err", r)
			}
		}()
		trigger.OnHookSessionRegistered(triggerCtx, userID, hookTokenID, localRowID, sessionKey, cwd)
	}()
}

// planSession 把一条事件翻译成“新行 + 改动”：会话状态只写
// running/idle（system-design 2.3），UserPromptSubmit 更新最近本地活动并
// 带上自定义标题（票 P2-02），StopFailure 与 Stop 同置 idle，Notification
// 不改状态，SessionEnd 记结束时间点但不进终态；其余事件清掉 ended_at——
// 会话结束后恢复时同一 session_id 沿用同一行（spike FINDINGS）。
// 载荷无法处理返回 ErrHookPayload 包装错误。
func planSession(eventName string, in Input, now time.Time) (*model.ClaudeSession, model.ClaudeSessionPatch, error) {
	switch eventName {
	case model.HookEventUserPromptSubmit:
		payload, err := model.DecodeUserPromptSubmit(in.Body)
		if err != nil {
			return nil, model.ClaudeSessionPatch{}, err
		}
		fresh := newSessionRow(in, payload.SessionID, payload.AgentID, model.ClaudeSessionStateRunning, now)
		patch := model.ClaudeSessionPatch{
			State:             model.ClaudeSessionStateRunning,
			LastEventAt:       &now,
			LastLocalPromptAt: &now,
			End:               model.EndResumed,
		}
		// session_title 只在用户自定义了会话标题时出现（票 P2-02）：
		// 空串不落库，不拿空值覆盖已有标题。
		if payload.SessionTitle != "" {
			title := payload.SessionTitle
			patch.Title = &title
		}
		applyCWD(&patch, &fresh, payload.CWD)
		return &fresh, patch, nil

	case model.HookEventPermissionRequest:
		payload, err := model.DecodePermissionRequest(in.Body)
		if err != nil {
			return nil, model.ClaudeSessionPatch{}, err
		}
		// 票 07：请求创建后挂起等待远程答复，会话在等待期间是 waiting
		// （system-design 3.1 第 3 步）；下一个入口事件自然把它带离 waiting。
		fresh := newSessionRow(in, payload.SessionID, payload.AgentID, model.ClaudeSessionStateWaiting, now)
		patch := model.ClaudeSessionPatch{
			State:       model.ClaudeSessionStateWaiting,
			LastEventAt: &now,
			End:         model.EndResumed,
		}
		if payload.PermissionMode != "" {
			mode := payload.PermissionMode
			patch.PermissionMode = &mode
		}
		applyCWD(&patch, &fresh, payload.CWD)
		return &fresh, patch, nil

	case model.HookEventStop:
		payload, err := model.DecodeStop(in.Body)
		if err != nil {
			return nil, model.ClaudeSessionPatch{}, err
		}
		// 接缝（票 11）：追问窗口、带指令续做与提醒在这里接入；
		// 本票一轮结束把会话置为 idle。
		// Stop 的载荷没有 agent_id（api.md 第 4 节）：只按主会话登记。
		fresh := newSessionRow(in, payload.SessionID, "", model.ClaudeSessionStateIdle, now)
		patch := model.ClaudeSessionPatch{
			State:       model.ClaudeSessionStateIdle,
			LastEventAt: &now,
			End:         model.EndResumed,
		}
		applyCWD(&patch, &fresh, payload.CWD)
		return &fresh, patch, nil

	case model.HookEventSessionEnd:
		payload, err := model.DecodeSessionEnd(in.Body)
		if err != nil {
			return nil, model.ClaudeSessionPatch{}, err
		}
		// 只记时间点：state 不动，后来事件到达时回到运行状态。
		fresh := newSessionRow(in, payload.SessionID, "", model.ClaudeSessionStateRunning, now)
		patch := model.ClaudeSessionPatch{
			LastEventAt: &now,
			End:         model.EndEnded,
			EndAt:       now,
		}
		return &fresh, patch, nil

	case model.HookEventStopFailure:
		payload, err := model.DecodeStopFailure(in.Body)
		if err != nil {
			return nil, model.ClaudeSessionPatch{}, err
		}
		// 一轮异常结束把会话置为 idle（票 P2-02）：与正常结束同一处理。
		// StopFailure 的载荷没有 agent_id：只按主会话登记。
		fresh := newSessionRow(in, payload.SessionID, "", model.ClaudeSessionStateIdle, now)
		patch := model.ClaudeSessionPatch{
			State:       model.ClaudeSessionStateIdle,
			LastEventAt: &now,
			End:         model.EndResumed,
		}
		applyCWD(&patch, &fresh, payload.CWD)
		return &fresh, patch, nil

	case model.HookEventNotification:
		payload, err := model.DecodeNotification(in.Body)
		if err != nil {
			return nil, model.ClaudeSessionPatch{}, err
		}
		// 本机确认提醒不改会话状态（票 P2-02）：状态机只由核心事件推进；
		// 只刷新最近活动并沿用同一行。载荷没有 agent_id：只按主会话登记。
		fresh := newSessionRow(in, payload.SessionID, "", model.ClaudeSessionStateRunning, now)
		patch := model.ClaudeSessionPatch{
			LastEventAt: &now,
			End:         model.EndResumed,
		}
		return &fresh, patch, nil

	default:
		return nil, model.ClaudeSessionPatch{}, model.ErrHookPayload
	}
}

// newSessionRow 构造首见的会话行：ID 由服务生成，属主与上报 Token 来自
// 鉴权结果。cwd、permission_mode 等字段由 patch 合入（repository 的
// UpsertClaudeSessionByKey 对新行同样应用 patch）。
func newSessionRow(in Input, sessionKey, agentID, state string, now time.Time) model.ClaudeSession {
	return model.ClaudeSession{
		ID:          newID(),
		UserID:      in.Token.UserID,
		APITokenID:  in.Token.ID,
		SessionKey:  sessionKey,
		AgentID:     agentID,
		State:       state,
		LastEventAt: &now,
		FirstSeenAt: now,
		CreatedAt:   now,
	}
}

// applyCWD 把 cwd 与项目名放进新行与改动（api.md 第 4 节的载荷字段）。
// SessionEnd 的载荷没有 cwd，跳过——不拿空值覆盖已有项目信息。
func applyCWD(patch *model.ClaudeSessionPatch, fresh *model.ClaudeSession, cwd string) {
	if cwd == "" {
		return
	}
	fresh.CWD = cwd
	fresh.ProjectName = model.ProjectNameFromCWD(cwd)
	name := fresh.ProjectName
	patch.CWD = &cwd
	patch.ProjectName = &name
}

// newID 生成 UUIDv7；熵不足时退回 v4，不为这个拒绝一次上报。
func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}
