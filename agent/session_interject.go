// 插话的代理侧（票 67，ADR-0018；票 69 增加收件箱快路）：服务器把网页的
// 插话作为一帧签名指令 instruction.interject 发来，代理走与 message.send
// 完全相同的入口门（HandleCommand 的急停、mode=off、每小时限额、
// require_signed=all 验签），通过后回 instruction.result。代理的全部责任
// 就是“这台电脑同意让电脑上的 Claude 接着做事”这道门：不起进程、不找会
// 话、不占并发名额、正文不落地。指令入队由服务器在收到应答后才做（服务侧
// interject.go）；拒绝走既有 error 帧（received=instruction.interject，带
// session_row_id，服务器按本机行 ID 路由到等待中的 HTTP 请求）。
//
// 票 69 立即送达：过门后若本机该会话键有收件箱条目（转发 hook 记录的地址
// 与令牌）、条目的 cwd 还在允许的文件夹里、本代理对该会话键没有存活进程
// （单写者，票 64 决策 73），就按 §13.5 的两行配方投递并把应答标
// delivered_via=inbox；任何一步不成立都按原因词回 fallback_reason 并照旧
// 走 hook 通道（服务器建排队指令）。地址与令牌不出这台电脑：本文件的错误
// 与日志只携带封闭词。
package main

import (
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// 票 69 的封闭词汇（与服务器侧 agentserver.InterjectDeliveredViaInbox /
// InterjectFallbackReasons 同一清单；这里不引用服务器常量是为了让代理在
// 独立构建时也自洽，两侧的用例各自钉住取值）。
const (
	interjectDeliveredViaInbox = "inbox" // 已写进该会话的收件箱
	interjectDecisionHook      = "hook"  // 投递失败退回 hook 通道（审计 Decision）
	// interjectAuditAction 是投递的本机审计动作（票 69 §2.5）：只带行 ID、
	// 来源 IP、Decision 与封闭的 Reason，不含地址、令牌、正文、错误原文。
	interjectAuditAction = "instruction.deliver"
	// fallback_reason 的封闭词（同步快路径用的四个；网络侧的
	// timeout/write_failed/connect_failed/internal 由 fallbackReasonOf 映射）。
	fallbackHookOnly = "hook_only" // 服务器要求只走 hook 通道（值守挂起中）
	fallbackNoInbox  = "no_inbox"  // 没有会话键或本机没有该会话的条目
	fallbackFolder   = "folder"    // 条目的 cwd 不在本代理允许的文件夹
	fallbackOwned    = "owned"     // 本代理对该会话键有存活进程（单写者）
)

// handleInterject 处理 instruction.interject：入口门已在 HandleCommand 走
// 过（与 message.send 同一道门，auditActionOf = instruction.interject）。
// 快慢路在本函数分岔：hook_only（服务器要求）、没有会话键、没有收件箱条
// 目、条目不能用（folder/owned）——都是本地毫秒级判定，同步回执不延迟；
// 只有真的要连管道才进独立协程（投递预算约 1.6s，读循环不被网络操作卡住，
// 与 handleResumableQuery 同一做法）。
func (m *SessionManager) handleInterject(frame agentserver.Frame) {
	if frame.HookOnly {
		// 值守挂起中服务器要求只走 hook 通道：已实测的近路优先。
		m.replyInterject(frame, "", fallbackHookOnly)
		return
	}
	if frame.ClaudeSessionID == "" {
		m.replyInterject(frame, "", fallbackNoInbox)
		return
	}
	entry, ok := readInboxEntry(m.inboxDir(), frame.ClaudeSessionID)
	if !ok {
		m.replyInterject(frame, "", fallbackNoInbox)
		return
	}
	if !agentserver.UnderWhitelist(entry.Cwd, m.cfg.Folders) {
		m.replyInterject(frame, "", fallbackFolder)
		return
	}
	if m.ownsClaudeSession(frame.ClaudeSessionID) {
		// 单写者（票 64 决策 73）：不能把话送进可能还开着的旧窗口，让它变
		// 成第二个写者。
		m.replyInterject(frame, "", fallbackOwned)
		return
	}
	go m.deliverInterject(frame, entry)
}

// deliverInterject 做投递尝试（独立协程）：两行配方交给收件箱，完成后回
// instruction.result 并落一条 instruction.deliver 审计。日志与审计只带封
// 闭词；panic 收敛成 internal，不拖垮代理进程。
func (m *SessionManager) deliverInterject(frame agentserver.Frame, entry inboxEntry) {
	defer func() {
		if r := recover(); r != nil {
			m.cfg.Log.Warn("inbox delivery failed", "reason", "internal")
			m.replyInterject(frame, "", "internal")
		}
	}()

	dialer := m.cfg.DialInbox
	if dialer == nil {
		dialer = defaultInboxDialer
	}
	via, reason := interjectDeliveredViaInbox, ""
	decision := interjectDeliveredViaInbox
	if err := deliverToInbox(dialer, entry, frame.Text); err != nil {
		reason = fallbackReasonOf(err)
		via = ""
		decision = interjectDecisionHook
		// 封闭词；错误原文（含管道地址）不进日志。
		m.cfg.Log.Warn("inbox delivery failed", "reason", reason)
	}
	m.cfg.Audit.Record(AuditEntry{
		Action:       interjectAuditAction,
		SessionRowID: frame.SessionRowID,
		ClientIP:     remoteGateIP(frame),
		Decision:     decision,
		Reason:       reason,
	})
	m.replyInterject(frame, via, reason)
}

// replyInterject 按 request_id 回执：deliveredVia 空 = 没走收件箱（服务器
// 照票 67 建排队指令），fallbackReason 只给服务器日志与审计 Meta。
func (m *SessionManager) replyInterject(frame agentserver.Frame, deliveredVia, fallbackReason string) {
	m.SendFrame(agentserver.Frame{
		Type:           agentserver.FrameInstructionResult,
		RequestID:      frame.RequestID,
		SessionRowID:   frame.SessionRowID,
		DeliveredVia:   deliveredVia,
		FallbackReason: fallbackReason,
	})
}

// inboxDir 是收件箱索引目录（配置为空用缺省；测试注入临时目录）。
func (m *SessionManager) inboxDir() string {
	if m.cfg.InboxDir != "" {
		return m.cfg.InboxDir
	}
	return DefaultInboxDir()
}

// ownsClaudeSession 报告本代理对同一 claude 会话键是否有存活进程（m.sessions
// 里 claudeSID 相同且未退出）。
func (m *SessionManager) ownsClaudeSession(claudeSID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, sess := range m.sessions {
		if sess != nil && sess.claudeSID == claudeSID && sess.state != stateExited {
			return true
		}
	}
	return false
}
