package ingest

import (
	"context"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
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
//   - 四个已知事件、Token 接入了该事件、载荷可用：登记会话，outcome=passed
//     （Stop 的值守分支记 held）；
//   - 四个已知事件、Token 未接入：只回空回应，不登记会话，outcome=unhandled；
//   - 四个已知事件、载荷无法处理（畸形 JSON、缺 session_id）：不登记会话，
//     outcome=failed；
//   - 其它事件（PreToolUse、SessionStart、Notification…）：只回空回应，
//     不登记会话，outcome=unhandled。
func (s *Service) Ingest(ctx context.Context, in Input) (model.HookResponse, model.HookEvent, error) {
	start := s.clock.Now()
	eventName, known := model.HookEventFromPath(in.EventPath)
	if !known {
		return s.finish(ctx, in, in.EventPath, model.HookOutcomeUnhandled, "", start, model.EmptyHookResponse())
	}
	// 事件接入策略（ADR-0007）：这条 Token 没接入的事件一律回空丢回本机，
	// 只记一条 unhandled 入口记录——不登记会话、不建请求/提醒、不存储。
	policy := in.Token.Policy()
	if !policy.EventPolicy[in.EventPath] {
		s.log.Info("hook event not connected for token",
			"event", in.EventPath, "token_id", in.Token.ID)
		return s.finish(ctx, in, eventName, model.HookOutcomeUnhandled, "", start, model.EmptyHookResponse())
	}
	fresh, patch, err := planSession(eventName, in, start)
	if err != nil {
		return s.finish(ctx, in, eventName, model.HookOutcomeFailed, "", start, model.EmptyHookResponse())
	}
	sess := s.registerSession(ctx, in, fresh, patch)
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
	return s.finish(ctx, in, eventName, model.HookOutcomePassed, sessionIDOf(sess), start, model.EmptyHookResponse())
}

// sessionIDOf 取会话行的 ID；登记失败时 sess 为 nil，入口记录里没有会话 ID。
func sessionIDOf(sess *model.ClaudeSession) string {
	if sess == nil {
		return ""
	}
	return sess.ID
}

// handleStop 处理一轮工作结束（ADR-0007）：把登记后的会话行、载荷与
// Token 值守策略交给 turns 编排，入口记录按分派结果记 held（值守挂起）或
// passed（立即放行）。编排返回错误按降级收尾：回空回应（失败即退回）。
// eventID 先生成：turn_end 与 followup 送达的 delivered_event_id 记它。
func (s *Service) handleStop(ctx context.Context, in Input, sess *model.ClaudeSession, start time.Time, policy model.APITokenPolicy) (model.HookResponse, model.HookEvent, error) {
	payload, err := model.DecodeStop(in.Body)
	if err != nil {
		return s.finish(ctx, in, model.HookEventStop, model.HookOutcomeFailed, sess.ID, start, model.EmptyHookResponse())
	}
	// eventID 先生成一次，入口记录与指令送达共用：delivered_event_id 记
	// 这次入口记录的 ID（api.md 第 8 节），与 prompt_submit 送达同款。
	eventID := newID()
	res, err := s.turns.HandleStop(ctx, turns.StopInput{
		UserID:      in.Token.UserID,
		Session:     *sess,
		Payload:     payload,
		HookEventID: eventID,
		Policy:      policy,
	})
	if err != nil {
		s.log.Error("turn coordination failed", "session_id", sess.ID, "err", err)
		return s.finishWithEventID(ctx, in, model.HookEventStop, model.HookOutcomePassed, sess.ID, start, model.EmptyHookResponse(), eventID)
	}
	outcome := res.Outcome
	if outcome == "" {
		outcome = model.HookOutcomePassed
	}
	return s.finishWithEventID(ctx, in, model.HookEventStop, outcome, sess.ID, start, res.Response, eventID)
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
// 并返回 nil（入口记录里没有会话 ID），上报本身照常放行。
func (s *Service) registerSession(ctx context.Context, in Input, fresh *model.ClaudeSession, patch model.ClaudeSessionPatch) *model.ClaudeSession {
	row, _, err := s.sessions.UpsertClaudeSessionByKey(ctx, fresh, patch)
	if err != nil {
		s.log.Warn("failed to register claude session",
			"session_key", fresh.SessionKey, "agent_id", fresh.AgentID,
			"token_id", in.Token.ID, "err", err)
		return nil
	}
	return row
}

// planSession 把一条事件翻译成“新行 + 改动”：会话状态只写本票可填的
// running/idle（system-design 2.3），UserPromptSubmit 更新最近本地活动，
// SessionEnd 记结束时间点但不进终态；其余三个事件清掉 ended_at——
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
