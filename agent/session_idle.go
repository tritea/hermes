// 空闲自动退场（票 75 阶段 B）：网页这边的 claude 进程在一轮 result 之后
// 若一直空闲——队列没有待发消息、没有未决的权限确认、用户没有刚点过停止、
// 没有待执行的重启计划（含“上下文已旧”）——到配置的时限就关 stdin 让进
// 程干净退出（research §7：result 后关 stdin 进程干净退出、exit 0），照常
// 走既有的进程退出上报路径。收尾的 exited 帧带 reason=idle，服务器把行收
// 敛为 idle 而不是 ended（不写 ended_at、不发“已结束”事件，行留在“打开
// 着的对话”组）。
//
// 计时只在轮边界（result）与“等首条输入”的 spawn 启动（进行中的一轮绝不
// 触发）；期间任何新消息写入 stdin / 用户指令先于到点改变会话状态，到点判
// 定在锁内复核，不再满足即弃权——等价于“重置计时”，下一个计时从下一轮
// result 起算。空闲退场后的下一条消息照常自动续开（票 10 场景 C），付一次
// CLI 启动固定成本（research §13.13：init ≈3.5 秒，与记录大小基本无关）。
package main

import (
	"time"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// scheduleIdleExitLocked 启动空闲退场计时（票 75）。调用方持 m.mu。排程只
// 做“能不能有计时”的最小守卫（功能关闭/没有进程/已在退场）；退场条件全部
// 由到点复核裁决（idleExitReadyLocked）——那是唯一权威判定，排程期再查
// perms/stopRequested 之类是冗余的（result 边界它们恒为空，防御留到到点一
// 处）。计时经 cfg.Clock 取（测试注入假时钟确定性推进）；注册与启动同步完
// 成，观察不到“计时还没注册”的窗口。
func (m *SessionManager) scheduleIdleExitLocked(sess *managedSession) {
	if m.cfg.IdleExit <= 0 || sess.proc == nil || sess.exiting {
		return
	}
	sess.idleGen++
	fire := m.cfg.Clock.After(m.cfg.IdleExit)
	go m.idleExitWatchdog(sess, sess.idleGen, sess.proc, fire)
}

// idleExitWatchdog 等空闲计时到点（或进程先退出）并复核退场条件：计时挂起
// 期间到达的新消息/新指令会改变被核对的任一状态（state/queue/perms/gen），
// 到点在锁内复核，不再满足即弃权。
func (m *SessionManager) idleExitWatchdog(sess *managedSession, gen int, proc *claudeProcess, fire <-chan time.Time) {
	select {
	case <-fire:
	case <-proc.Wait():
		return // 进程先退出（用户结束/崩溃/收尾）：没有可退场的
	}
	m.mu.Lock()
	// 计时已被取代（新轮次重新计时/用户停止作废/重启换了进程/会话已收尾）：
	// 旧计时对现在的进程没有发言权。
	if m.sessions[sess.rowID] != sess || sess.idleGen != gen || sess.proc != proc {
		m.mu.Unlock()
		return
	}
	if !m.idleExitReadyLocked(sess) {
		m.mu.Unlock()
		return
	}
	// 定性 + 关 stdin。exiting 同时置位：收尾前的窗口里到达的 message.send
	// 按“无存活进程”自动续开（session.go 的 idle 分支），而不是写必死的
	// stdin；这期间到达的权限请求也照票 42 就地拒绝。
	sess.exitReason = agentserver.SessionExitReasonIdle
	sess.exiting = true
	m.mu.Unlock()
	// 关 stdin 在锁外做（与 handleStop/换模型重启同一风格）：并发下用户此刻
	// 点了结束也只是先清掉定性，两个 CloseStdin 后到的那次报错无害。
	if err := proc.CloseStdin(); err != nil {
		m.cfg.Log.Warn("failed to close stdin for idle exit", "session_row_id", sess.rowID, "err", err)
	}
}

// idleExitReadyLocked 报告会话此刻是否满足空闲退场条件（票 75）。调用方持
// m.mu。这是到点复核的唯一权威判定：计时挂起期间任何新消息/新指令都会改
// 变这里核对的任一状态。
func (m *SessionManager) idleExitReadyLocked(sess *managedSession) bool {
	if sess.exiting {
		return false // 已在退场/排空中：不重复定性
	}
	// idle 轮间，或无首条消息的 resume/fork 的 spawning 等待（票 75 审查：
	// “复制一份继续/在电脑上继续”拉起后没人发话的进程最能空闲）——两者之
	// 外都在干活，绝不退场。
	canExit := sess.state == stateIdle ||
		(sess.state == stateSpawning && sess.awaitingFirstInput && len(sess.queue) == 0)
	if !canExit {
		return false
	}
	if len(sess.perms) > 0 {
		return false // 有 permission request 在等用户：退场会废弃这一轮
	}
	if sess.stopRequested {
		return false // 刚点过停止（打断在途）：退场定性归用户
	}
	if sess.pendingSwitch || sess.relaunch != nil {
		return false // 有待执行的换模型重启：退场会把计划丢掉
	}
	if entry := m.follow[sess.rowID]; entry != nil && entry.staleContext {
		return false // 上下文已旧：下一条消息要走重启，同一时间不退场
	}
	return true
}
