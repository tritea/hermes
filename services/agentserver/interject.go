// interject.go 是插话（票 67，ADR-0018）的服务器侧：POST /agent/sessions/interject
// 经在线远程助手往返一次——服务器把请求作为一帧签名的 instruction.interject
// 发给网页选定的那台在线远程助手，代理走与 message.send 完全相同的入口门
// （急停、代理模式、每小时限额、要求签名时验签），通过后回
// instruction.result，服务器此时才把指令入队。
//
// 服务器验不了签名：已配对设备的公钥只存在代理本机的 paired_devices.json
// （ADR-0013 零密钥），而指令的送达点全在服务器。经远程助手往返验签，谁能
// 让电脑上的 Claude 接着做事，与发消息同一道门；拒绝原因与审计落在电脑上。
// 同一本机行同时只允许一条插话在途。
package agentserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/services"
)

// DefaultInterjectTimeout 是服务器等待 instruction.result 的上限（票 67）：
// 入口门与验签都在代理本机，15 秒与配对往返同一量级。
const DefaultInterjectTimeout = 15 * time.Second

// 插话特有的 409 conflict 文案（票 67）。
const (
	interjectTakenOverMsg = "这条对话由网页这边在跑，直接发消息即可"
	interjectNoHookMsg    = "这台电脑还没装 Hermes 的 hook，留的话送不到电脑上的对话"
	interjectInFlightMsg  = "这条对话已有一条插话在途，请等它送达或撤销后再试"
)

// interjectWaiter 是一次在途插话（按本机行 ID 互斥）；requestID 与下发的
// instruction.interject 帧一致，应答必须带上同一个编号才算数（票 67 审查：
// 迟到/错配的应答不得结束本次请求）。
type interjectWaiter struct {
	tokenID   string
	rowID     string
	requestID string
	ch        chan Frame
}

// InterjectInput 是插话的请求：SessionID 是页面上的行 ID（本机行或只读跟随
// 行都行，按解析规则找到本机行）；AgentID 是远程助手的公开 ID（与"看进展"
// 同一个）；Text 是插话正文；Auth 是指令签名信封（服务器只验形状，验签在
// 代理本机）。
type InterjectInput struct {
	SessionID string
	AgentID   string
	Text      string
	Auth      *CommandAuth
}

// Interject 是插话的主路径：正文校验 → 信封形状 → 解析本机行 → 代理归属
// 404 → 在线 409 → 白名单预检 → 在途互斥 409 → 发 instruction.interject 帧
// → 等应答/错误帧/超时/ctx → 应答后才入队 → 审计 instruction.created →
// 返回指令对象。
func (s *Service) Interject(ctx context.Context, userID string, in InterjectInput) (*model.Instruction, error) {
	trimmed := strings.TrimSpace(in.Text)
	if issues := model.ValidateInstructionBody(trimmed); len(issues) > 0 {
		return nil, services.ValidationError(issues)
	}
	if err := validateCommandAuth(in.Auth); err != nil {
		return nil, err
	}
	local, err := s.interjectLocalRow(ctx, userID, in.SessionID)
	if err != nil {
		return nil, err
	}
	tok, err := s.agentToken(ctx, userID, in.AgentID)
	if err != nil {
		return nil, err
	}
	if !s.registry.Online(tok.ID) {
		return nil, offlineErr()
	}
	if err := s.precheckWhitelist(tok.ID, local.CWD); err != nil {
		return nil, err
	}
	requestID := uuid.NewString()
	wait := &interjectWaiter{
		tokenID:   tok.ID,
		rowID:     local.ID,
		requestID: requestID,
		ch:        make(chan Frame, 1),
	}
	s.interjectMu.Lock()
	if _, busy := s.pendingInterjects[local.ID]; busy {
		s.interjectMu.Unlock()
		return nil, services.NewError(409, model.CodeConflict, interjectInFlightMsg)
	}
	s.pendingInterjects[local.ID] = wait
	s.interjectMu.Unlock()
	defer s.removeInterject(local.ID, wait)

	// 值守挂起中只走 hook 通道（票 69）：挂起中的 Stop hook 正在等回应，队列
	// 里一有指令立刻 followup 送达（票 67 实测），比收件箱更准；帧上的
	// hook_only 让代理跳过收件箱直接回执。判定与详情的 hold_until 同一口径
	// （sessions/interject.go 的 followup_until 未到期）。
	hookOnly := local.FollowupUntil != nil && local.FollowupUntil.After(s.clock.Now())

	if !s.registry.Send(tok.ID, Frame{
		Type:            FrameInstructionInterject,
		SessionRowID:    local.ID,
		ClaudeSessionID: local.SessionKey,
		RequestID:       requestID,
		Text:            trimmed,
		Auth:            in.Auth,
		ClientIP:        contextx.IP(ctx),
		HookOnly:        hookOnly,
	}) {
		return nil, offlineErr()
	}

	timer := time.NewTimer(s.interjectTimeout)
	defer timer.Stop()
	select {
	case frame := <-wait.ch:
		if frame.Type == FrameError {
			return nil, InterjectRejectError(frame.Error)
		}
		if s.instructions == nil || s.audit == nil {
			return nil, internalErr()
		}
		// 票 69 立即送达：代理过门后可能已把正文写进电脑上该会话的收件箱。
		// 只有 inbox 这一个取值建已送达的指令；其他非空值按空处理（照票 67
		// 排队）并记 Warn；老代理不带新字段时与现状逐字节一致。
		deliveredVia := frame.DeliveredVia
		if deliveredVia != "" && deliveredVia != InterjectDeliveredViaInbox {
			s.log.Warn("interject result with unknown delivered_via treated as fallback",
				"row_id", local.ID, "delivered_via", deliveredVia)
			deliveredVia = ""
		}
		var instruction *model.Instruction
		if deliveredVia == InterjectDeliveredViaInbox {
			instruction, err = s.instructions.CreateDeliveredViaInbox(ctx, userID, local.ID, trimmed)
		} else {
			// 应答通过后才入队：指令挂在本机行上，"下一轮结束"送达（ADR-0008）。
			instruction, err = s.instructions.CreateWithDelivery(ctx, userID, local.ID, trimmed,
				model.InstructionViaWeb, true, false)
		}
		if err != nil {
			return nil, err
		}
		s.recordInterjectAudit(ctx, userID, in.AgentID, local.ID, deliveredVia, frame.FallbackReason)
		return instruction, nil
	case <-timer.C:
		return nil, services.NewError(504, model.CodeAgentOffline, "电脑没有回应，请稍后再试")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// latestMainHookRow 从 ListHookRowsBySessionKey 的结果（last_event_at 最新
// 的在前）里取第一条主行（agent_id 为空；子代理行不参与）。没有返回 false。
func latestMainHookRow(rows []model.ClaudeSession) (model.ClaudeSession, bool) {
	for i := range rows {
		if rows[i].AgentID == "" {
			return rows[i], true
		}
	}
	return model.ClaudeSession{}, false
}

// interjectLocalRow 解析插话挂靠的本机行（规划 §0 第 2 条 + 票 68 审查
// 第 13 条）：页面行是 hooks 用途的本机行 → 就是它；页面行是只读跟随行
// → 取同一会话键下属主 hooks 用途里 last_event_at 最新的主行；没有 →
// 409 conflict（没有装 Hermes hook）。页面行是 view_only=false 的代理行：
// 网页进程还在驱动（running/waiting）→ 409 conflict "直接发消息即可"；
// 进程没在驱动（idle/ended）→ 与只读跟随行同一规则按本机主行给出（电脑上
// 的窗口可能在写，可以留话）。Token 用途查不到（接入码已删除）→ 409
// conflict，与详情的不可插话一致。
func (s *Service) interjectLocalRow(ctx context.Context, userID, sessionID string) (*model.ClaudeSession, error) {
	if s.sessions == nil || s.sessionAdmin == nil {
		return nil, internalErr()
	}
	row, err := s.sessions.GetOwnedSession(ctx, userID, sessionID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, services.NewError(404, model.CodeNotFound, "资源不存在，或不属于当前用户")
		}
		return nil, fmt.Errorf("failed to load interject session row: %w", err)
	}
	resolveHookRow := func() (*model.ClaudeSession, error) {
		rows, err := s.sessionAdmin.ListHookRowsBySessionKey(ctx, userID, row.SessionKey)
		if err != nil {
			return nil, fmt.Errorf("failed to list hook rows for interject: %w", err)
		}
		picked, ok := latestMainHookRow(rows)
		if !ok {
			return nil, services.NewError(409, model.CodeConflict, interjectNoHookMsg)
		}
		return &picked, nil
	}
	if row.ViewOnly {
		return resolveHookRow()
	}
	purpose, err := s.sessions.TokenPurposeByID(ctx, userID, row.APITokenID)
	if err != nil {
		return nil, fmt.Errorf("failed to load token purpose for interject: %w", err)
	}
	switch purpose {
	case model.APITokenPurposeHooks:
		return row, nil
	case model.APITokenPurposeAgent:
		driving := row.EndedAt == nil &&
			(row.State == model.ClaudeSessionStateRunning || row.State == model.ClaudeSessionStateWaiting)
		if driving {
			// 网页进程在驱动：直接发消息即可，不走插话。
			return nil, services.NewError(409, model.CodeConflict, interjectTakenOverMsg)
		}
		return resolveHookRow()
	default:
		// 接入码已删除（Token 行查不到，用途为空串）或其他未知用途：hooks
		// 接入码没了，Stop 不会再落到这行上——与详情的 enabled=false 一致，
		// 不可插话（票 67 审查）。
		return nil, services.NewError(409, model.CodeConflict, interjectNoHookMsg)
	}
}

// recordInterjectAudit 尽力而为地写一条 instruction.created（票 67）：审计
// 失败只记日志，不影响已入队的指令；正文不进审计。TargetType 用
// claude_session；Meta 记 via=interject、代理公开 ID 与本机行 ID。票 69 起：
// 立即送达时加 delivered_via=inbox；代理给了退回原因时加 fallback_reason
// （封闭词汇原样记录，服务器不解释语义——网页按指令的 status/delivered_via
// 渲染气泡，退回就是票 67 的"排队中"）。
func (s *Service) recordInterjectAudit(ctx context.Context, userID, agentID, localRowID, deliveredVia, fallbackReason string) {
	meta := map[string]any{
		"via":            "interject",
		"agent_id":       agentID,
		"session_row_id": localRowID,
	}
	if deliveredVia == InterjectDeliveredViaInbox {
		meta["delivered_via"] = deliveredVia
	} else if fallbackReason != "" {
		meta["fallback_reason"] = fallbackReason
	}
	entry := &model.AuditEntry{
		ID:         uuid.NewString(),
		UserID:     userID,
		IP:         contextx.IP(ctx),
		Action:     model.AuditInstructionCreated,
		TargetType: model.AuditTargetClaudeSession,
		TargetID:   localRowID,
		Meta:       meta,
		CreatedAt:  s.clock.Now(),
	}
	if err := s.audit.Create(ctx, entry); err != nil {
		s.log.Warn("failed to record instruction.created audit",
			"user_id", userID, "row_id", localRowID, "err", err)
	}
}

// removeInterject 清理一个等待表项（只删自己那一份，避免误删新插话）。
func (s *Service) removeInterject(rowID string, wait *interjectWaiter) {
	s.interjectMu.Lock()
	if s.pendingInterjects[rowID] == wait {
		delete(s.pendingInterjects, rowID)
	}
	s.interjectMu.Unlock()
}

// failInterject 把一次拒绝投递给等待者（代理错误帧路径，票 67）：用原样
// 码，不归一成 internal——unknown_frame 必须映射成"请先更新"。
func (s *Service) failInterject(tokenID, rowID, code string) {
	s.interjectMu.Lock()
	wait, ok := s.pendingInterjects[rowID]
	if ok && wait.tokenID == tokenID {
		delete(s.pendingInterjects, rowID)
	} else {
		ok = false
	}
	s.interjectMu.Unlock()
	if !ok {
		s.log.Warn("interject error for unknown waiter dropped",
			"token_id", tokenID, "row_id", rowID, "error", code)
		return
	}
	select {
	case wait.ch <- Frame{Type: FrameError, Error: code, Received: FrameInstructionInterject, SessionRowID: rowID}:
	default:
	}
}

// failInterjects 失败某 Token 名下全部在途插话（下线/连接替换）。
func (s *Service) failInterjects(tokenID, code string) {
	s.interjectMu.Lock()
	var waiters []*interjectWaiter
	for rowID, wait := range s.pendingInterjects {
		if wait.tokenID == tokenID {
			waiters = append(waiters, wait)
			delete(s.pendingInterjects, rowID)
		}
	}
	s.interjectMu.Unlock()
	for _, wait := range waiters {
		select {
		case wait.ch <- Frame{Type: FrameError, Error: code, Received: FrameInstructionInterject, SessionRowID: wait.rowID}:
		default:
		}
	}
}

// handleInterjectResult 处理 instruction.result（代理→服务器，票 67）：严格
// seq 门；按本机行 ID、代理与请求编号三者同时匹配才投递给等待中的 HTTP 请
// 求；迟到/错配/未知应答只记日志丢弃（水位照常推进，与 handleModelResult
// 同一模式）。核对 request_id（票 67 审查）：同一行上旧请求超时后新请求已
// 在等待时，旧请求迟到的应答不能当成本条请求的验证结果。
func (s *Service) handleInterjectResult(tok model.APIToken, frame Frame, watermark *int64) *Frame {
	if frame.Seq != *watermark+1 {
		return nil
	}
	if frame.SessionRowID == "" {
		return s.invalidFrame(frame)
	}
	*watermark = frame.Seq
	s.interjectMu.Lock()
	wait, ok := s.pendingInterjects[frame.SessionRowID]
	matched := ok && wait.tokenID == tok.ID && wait.requestID == frame.RequestID
	s.interjectMu.Unlock()
	if !matched {
		s.log.Warn("interject result for unknown waiter dropped",
			"token_id", tok.ID, "row_id", frame.SessionRowID, "request_id", frame.RequestID)
		return nil
	}
	select {
	case wait.ch <- frame:
	default:
	}
	return nil
}
