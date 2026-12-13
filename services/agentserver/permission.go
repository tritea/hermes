// 权限转发（票 03、spec 3 决策 7）：代理上传的 permission.request（claude
// 的 can_use_tool 控制帧拦截）桥接进现有请求审批域——落一条 kind=permission
// 的请求行（web 收件箱、通知、wait_seconds/超时拒绝、决策 REST 全部复用，
// 零新增 UI），阻塞等待终态后按决策映射回 control_response 的语义，经
// permission.decision 下发。协议必须回执（spec 3.7：远程权限超时恒为拒绝）；
// 决策回执不因代理断联丢失——离线期间进按 Token 的补投队列，重连登记时冲掉。
package agentserver

import (
	"context"
	"encoding/json"
	"errors"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services/requests"
)

// timeoutDenyMessage 是超时/过期路径 deny 回执的附言（spec 3.7：远程权限
// 超时恒为拒绝；用户没配 deny_message 时用这句兜底）。
const timeoutDenyMessage = "审批超时"

// PermissionAwaiter 是请求审批域的桥接能力（接口定义在使用方，ADR-0006）：
// 创建一条 permission 请求行并阻塞等待决策——wait_seconds、超时拒绝、通知、
// 事件流、挂起上限的语义全部复用 requests 域。由 services/requests.Service 实现。
type PermissionAwaiter interface {
	AwaitPermission(ctx context.Context, in requests.AwaitInput) (requests.AwaitResult, error)
}

// handlePermissionRequest 处理 permission.request：seq 幂等（重复帧会落成
// 第二条请求行，必须先挡）、字段校验、按属主条件查会话行（ADR-0006，对不上
// 的行不给探测通道），全部通过后异步桥接——等待决策不能堵住读循环（其余帧、
// 其他会话不受影响）。
func (s *Service) handlePermissionRequest(ctx context.Context, tok model.APIToken, frame Frame, watermark *int64) *Frame {
	if frame.Seq != *watermark+1 {
		return nil // WHY：帧序号重复/乱序/跳号按幂等丢弃（ADR-0013、spec 5）
	}
	if frame.SessionRowID == "" || frame.ToolUseID == "" || frame.ToolName == "" || !json.Valid(frame.ToolInput) {
		return s.invalidFrame(frame)
	}
	// 行查找走属主条件：行不存在或不属该属主按 unknown_session 回帧
	//（与 messages.append / session.state 同一防探测语义）。
	row, err := s.sessions.GetOwnedSession(ctx, tok.UserID, frame.SessionRowID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return &Frame{Type: FrameError, Error: "unknown_session", Received: FramePermissionRequest}
		}
		s.log.Warn("failed to load agent session for permission",
			"token_id", tok.ID, "row_id", frame.SessionRowID, "err", err)
		return &Frame{Type: FrameError, Error: "internal", Received: FramePermissionRequest}
	}
	*watermark = frame.Seq
	go s.bridgePermission(tok, *row, frame)
	return nil
}

// bridgePermission 把一次 can_use_tool 桥接进请求审批域（票 03）：按行上的
// 会话上下文构造载荷，阻塞等待终态，构造决策帧并下发。等待用脱离连接的
// ctx：网页关闭/代理断联不提前拒绝（spec 3.7），等待窗口到点按超时路径
// 兜底——协议必须回执，回执丢了 claude 会挂死在 can_use_tool 上。
func (s *Service) bridgePermission(tok model.APIToken, row model.ClaudeSession, ask Frame) {
	// WHY context.WithoutCancel：连接断开不会取消这次等待（断联不提前拒绝）；
	// 服务器关闭随进程消亡，遗留 pending 行由启动接缝标 abandoned。
	ctx := context.WithoutCancel(context.Background())
	res, err := s.permissions.AwaitPermission(ctx, requests.AwaitInput{
		UserID:          tok.UserID,
		APITokenID:      tok.ID,
		ClaudeSessionID: row.ID,
		Payload: model.PermissionRequestPayload{
			SessionID: row.SessionKey,
			CWD:       row.CWD,
			ToolName:  ask.ToolName,
			ToolInput: append(json.RawMessage(nil), ask.ToolInput...),
		},
		// 票 24：代理发来的挑战原样暂存，网页从请求详情读取验签。
		Challenge: &requests.AgentChallenge{
			ProxyFP:     ask.ProxyFP,
			Risk:        ask.Risk,
			RiskReasons: ask.RiskReasons,
			ToolUseID:   ask.ToolUseID,
			Nonce:       ask.Nonce,
			ExpiresAt:   ask.ExpiresAt,
			ProxySig:    ask.ProxySig,
		},
	})
	decision := Frame{
		Type:            FramePermissionDecision,
		SessionRowID:    row.ID,
		ClaudeSessionID: row.SessionKey,
		ToolUseID:       ask.ToolUseID,
	}
	if err != nil {
		// 失败即退回但协议必须回执：桥接出错也回 deny，决不让 claude
		// 挂死在 can_use_tool 上。
		s.log.Error("permission bridge failed",
			"row_id", row.ID, "tool_use_id", ask.ToolUseID, "err", err)
		decision.Decision = PermissionDecisionDeny
		decision.Message = timeoutDenyMessage
	} else {
		fillDecision(&decision, res)
		decision.Approval = res.Approval // 票 24：批准证明透传（验签在本机）
		// 票 28：只在 allow 决策上透传“本对话内不再询问”（校验在决策入口
		// 已保证组合合法；deny 帧不带该字段）。
		decision.RememberTool = res.RememberTool && decision.Decision == PermissionDecisionAllow
	}
	s.sendDecision(tok.ID, decision)
}

// fillDecision 把请求审批域的终态映射成 control_response 语义（票 03）：
//   - allow 形态（approved/answered/plan_approved）→ allow，updatedInput
//     回填请求里的原样 input（claude 以它执行工具调用）
//   - denied / denied_timeout → deny，附言取决策附言，未配置时回“审批超时”
//   - denied_interrupt → deny 另带 Interrupt（代理补发 interrupt 控制帧）
//   - 空回应形态（expired/handed_back/client_gone/abandoned）→ deny“审批超时”：
//     远程权限没有“不带回决定”的选项，claude 的 control_response 必须回执
func fillDecision(frame *Frame, res requests.AwaitResult) {
	resp := res.Response
	row := res.Request
	switch resp.Kind {
	case model.HookResponseAllow, model.HookResponseAnswered, model.HookResponsePlanApproved:
		frame.Decision = PermissionDecisionAllow
		input := resp.UpdatedInput
		if len(input) == 0 && row != nil {
			// permission 类正文就是原样 tool_input（model.BuildRequestContent），
			// approved 的 allow 形态本身不带 updatedInput，从这里取。
			input = row.Content
		}
		frame.UpdatedInput = input
	case model.HookResponseDenyInterrupt:
		frame.Decision = PermissionDecisionDeny
		frame.Interrupt = true
		frame.Message = denyMessageOf(resp)
	case model.HookResponseDeny:
		frame.Decision = PermissionDecisionDeny
		frame.Message = denyMessageOf(resp)
	default:
		// HookResponseEmpty：远程恒拒（spec 3.7），附言统一“审批超时”。
		frame.Decision = PermissionDecisionDeny
		frame.Message = timeoutDenyMessage
	}
}

// denyMessageOf 取决策附言：决策没带附言（含超时未配置 deny_message）时
// 回“审批超时”兜底——deny 回执的 message 是 claude 的 tool_result 正文，
// 不能是空。
func denyMessageOf(resp model.HookResponse) string {
	if resp.Message != "" {
		return resp.Message
	}
	return timeoutDenyMessage
}

// sendDecision 下发决策帧：代理在线直发；离线时进按 Token 的补投队列
// （断联兜底：回执不能丢，丢了 claude 挂死在等待里）。
// WHY 直发与入队都在 pendingMu 内：上线回调的补投（flushPendingDecisions）
// 持同一把锁，两者串行化——否则“Send 判定离线 → 重连补投跑空 → 才入队”
// 的交错会把回执永远留在队里（重连后再无 flush 触发）。
func (s *Service) sendDecision(tokenID string, frame Frame) {
	s.pendingMu.Lock()
	if s.registry.Send(tokenID, frame) {
		s.pendingMu.Unlock()
		return
	}
	s.pendingDecisions[tokenID] = append(s.pendingDecisions[tokenID], frame)
	s.pendingMu.Unlock()
	s.log.Warn("permission decision queued for redelivery",
		"token_id", tokenID, "tool_use_id", frame.ToolUseID)
}

// flushPendingDecisions 是注册表的上线回调：补投离线期间排队的决策帧；
// 补投仍失败的留在队尾等下一次重连。与 sendDecision 同锁串行化（见上），
// Send 是非阻塞投递，持锁遍历不会拖住发布方。
func (s *Service) flushPendingDecisions(tokenID string) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	frames := s.pendingDecisions[tokenID]
	delete(s.pendingDecisions, tokenID)
	for _, frame := range frames {
		if !s.registry.Send(tokenID, frame) {
			s.pendingDecisions[tokenID] = append(s.pendingDecisions[tokenID], frame)
		}
	}
}
