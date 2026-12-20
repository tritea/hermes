// 插话的代理侧（票 67，ADR-0018）：服务器把网页的插话作为一帧签名指令
// instruction.interject 发来，代理走与 message.send 完全相同的入口门
// （HandleCommand 的急停、mode=off、每小时限额、require_signed=all 验签），
// 通过后回 instruction.result。代理的全部责任就是“这台电脑同意让电脑上的
// Claude 接着做事”这道门：不起进程、不找会话、不占并发名额、正文不落地。
// 指令入队由服务器在收到应答后才做（服务侧 interject.go）；拒绝走既有
// error 帧（received=instruction.interject，带 session_row_id，服务器按本
// 机行 ID 路由到等待中的 HTTP 请求）。
package main

import (
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// handleInterject 处理 instruction.interject（票 67）：入口门已在
// HandleCommand 走过（与 message.send 同一道门，auditActionOf =
// instruction.interject），这里只按 request_id 回执——服务器按本机行 ID
// 找等待者，应答到齐才入队。不读 m.sessions、不找跟随条目、不落正文：
// 帧里的 session_row_id 是服务器侧的本机行 ID，代理不认识它，也不需要。
func (m *SessionManager) handleInterject(frame agentserver.Frame) {
	m.SendFrame(agentserver.Frame{
		Type:         agentserver.FrameInstructionResult,
		RequestID:    frame.RequestID,
		SessionRowID: frame.SessionRowID,
	})
}
