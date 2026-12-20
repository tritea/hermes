// 对话内切换模型与推理强度（票 58，spec 决策 66）：服务器发起同步的
// session.set_model，等待代理回 session.model_result（≤ DefaultModelSwitch
// Timeout），成功才写会话行。同一行同时只允许一个在途切换；代理离线、
// 超时、错误帧与应答四条路径都清理等待表项。
//
// 服务器只做语法与“当前上报清单内”的预检——权威判定在代理本机。老代理
// 收到 session.set_model 回 unknown_frame（水位照常推进），这里映射成
// “请先更新远程助手”，不是 internal。
package agentserver

import (
	"context"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/services"
)

// modelSwitchWaiter 是一次在途切换（按会话行 ID 互斥）。
type modelSwitchWaiter struct {
	tokenID string
	rowID   string
	ch      chan Frame
}

// handleModelResult 处理 session.model_result（代理→服务器，票 58）：严格
// seq 门；按会话行 ID 投递给等待中的 HTTP 请求；迟到/未知应答只记日志丢弃
// （水位照常推进，与 handlePairResult 同一模式）。
func (s *Service) handleModelResult(tok model.APIToken, frame Frame, watermark *int64) *Frame {
	if frame.Seq != *watermark+1 {
		return nil
	}
	if frame.SessionRowID == "" {
		return s.invalidFrame(frame)
	}
	*watermark = frame.Seq
	s.switchMu.Lock()
	wait, ok := s.pendingSwitches[frame.SessionRowID]
	if ok {
		delete(s.pendingSwitches, frame.SessionRowID)
	}
	s.switchMu.Unlock()
	if !ok || wait.tokenID != tok.ID {
		s.log.Warn("model result for unknown switch dropped",
			"token_id", tok.ID, "row_id", frame.SessionRowID)
		return nil
	}
	owned := frame
	select {
	case wait.ch <- owned:
	default:
	}
	return nil
}

// failModelSwitch 把一次拒绝投递给等待者（代理错误帧路径，票 58）。
func (s *Service) failModelSwitch(tokenID, rowID, code string) {
	s.switchMu.Lock()
	wait, ok := s.pendingSwitches[rowID]
	if ok && wait.tokenID == tokenID {
		delete(s.pendingSwitches, rowID)
	} else {
		ok = false
	}
	s.switchMu.Unlock()
	if !ok {
		s.log.Warn("model switch error for unknown waiter dropped",
			"token_id", tokenID, "row_id", rowID, "error", code)
		return
	}
	select {
	case wait.ch <- Frame{Type: FrameError, Error: code, Received: FrameSessionSetModel, SessionRowID: rowID}:
	default:
	}
}

// failModelSwitches 失败某 Token 名下全部在途切换（下线/连接替换）。
func (s *Service) failModelSwitches(tokenID, code string) {
	s.switchMu.Lock()
	var waiters []*modelSwitchWaiter
	for rowID, wait := range s.pendingSwitches {
		if wait.tokenID == tokenID {
			waiters = append(waiters, wait)
			delete(s.pendingSwitches, rowID)
		}
	}
	s.switchMu.Unlock()
	for _, wait := range waiters {
		select {
		case wait.ch <- Frame{Type: FrameError, Error: code, Received: FrameSessionSetModel, SessionRowID: wait.rowID}:
		default:
		}
	}
}

// removeSwitch 清理一个等待表项（只删自己那一份，避免误删新切换）。
func (s *Service) removeSwitch(rowID string, wait *modelSwitchWaiter) {
	s.switchMu.Lock()
	if s.pendingSwitches[rowID] == wait {
		delete(s.pendingSwitches, rowID)
	}
	s.switchMu.Unlock()
}

// SwitchSessionModel 切换一条远程会话的模型/推理强度（票 58）：
// 语法 → 属主/来源 404 → 在线 409 → 当前清单预检 409 → 在途互斥 409 →
// 发 session.set_model → 等应答/错误帧/超时/ctx → 写行 → 返回刷新后的行。
// 请求返回前行走旧值，返回 200 后行即新值（网页在途期禁用发送）。
func (s *Service) SwitchSessionModel(ctx context.Context, userID, rowID string, choice ModelChoice, auth ...*CommandAuth) (*model.ClaudeSession, error) {
	choice = TrimModelChoice(choice)
	if err := ValidateModelSyntax(choice.Model, choice.Effort); err != nil {
		return nil, err
	}
	if err := validateCommandAuth(firstAuth(auth)); err != nil {
		return nil, err
	}
	row, ok, err := s.loadAgentSession(ctx, userID, rowID)
	if err != nil {
		return nil, err
	}
	// 票 65 审查：只读跟随行不能切换模型（可能触发自动续开起进程）；
	// 接管只走 session.resume。
	if row != nil && row.ViewOnly {
		return nil, readOnlyFollowErr()
	}
	if !ok || !s.registry.Online(row.APITokenID) {
		return nil, offlineErr()
	}
	ann, err := s.whitelistOf(row.APITokenID)
	if err != nil {
		return nil, err
	}
	if err := CheckModelChoice(ann, choice); err != nil {
		return nil, err
	}
	wait := &modelSwitchWaiter{
		tokenID: row.APITokenID,
		rowID:   row.ID,
		ch:      make(chan Frame, 1),
	}
	s.switchMu.Lock()
	if _, busy := s.pendingSwitches[row.ID]; busy {
		s.switchMu.Unlock()
		return nil, services.NewError(409, model.CodeConflict, "这个对话正在切换模型，请稍后再试")
	}
	s.pendingSwitches[row.ID] = wait
	s.switchMu.Unlock()
	defer s.removeSwitch(row.ID, wait)

	sent := s.registry.Send(row.APITokenID, Frame{
		Type:            FrameSessionSetModel,
		SessionRowID:    row.ID,
		ClaudeSessionID: row.SessionKey,
		RequestID:       uuid.NewString(),
		Model:           choice.Model,
		Effort:          choice.Effort,
		Auth:            firstAuth(auth),
		ClientIP:        contextx.IP(ctx),
	})
	if !sent {
		return nil, offlineErr()
	}

	timeout := s.modelSwitchTimeout
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case frame := <-wait.ch:
		if frame.Type == FrameError {
			return nil, ModelChoiceError(frame.Error)
		}
		if s.sessionAdmin == nil {
			return nil, internalErr()
		}
		if err := s.sessionAdmin.UpdateAgentSessionModel(ctx, userID, row.ID, frame.Model, frame.Effort); err != nil {
			return nil, err
		}
		s.switchMu.Lock()
		delete(s.pendingSwitches, row.ID)
		s.switchMu.Unlock()
		return s.sessions.GetOwnedSession(ctx, userID, row.ID)
	case <-timer.C:
		return nil, services.NewError(504, model.CodeAgentOffline, "电脑没有回应，请稍后再试")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
