// 对话内切换模型与推理强度（票 58，spec 决策 66）。“下一轮生效”= 下一条
// message.send 到达且会话 idle 时原地重启进程：CLI 没有已核实的进程内换
// 模型手段，而进程在轮间常驻。正在跑的轮次完全不碰；重启形态与自动续开
// （tryAutoResume）相同，只是会话对象不删、不上报 exited。
//
// 单写者：先等旧进程 Wait() 返回再 spawn（事件通道先关的那条路径可能在
// 进程仍活着时进 finishSession，见 plan §3.4）；新进程仍是同一行的唯一
// 写者。旧进程关 stdin 后 10 秒仍不退出就看门狗 Kill。
package main

import (
	"context"
	"os"
	"time"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// handleSetModel 处理 session.set_model（票 58）：入口门已在 HandleCommand
// 走过（签名 + 急停 + 限流，auditActionOf = session.set_model）→ 按本机清单
// 解析取值 → 有存活会话则记“下一轮取值”，没有存活会话只校验 → 回应答。
// 清单外回 model_not_allowed（错误帧带 session_row_id 与白话 message）。
func (m *SessionManager) handleSetModel(frame agentserver.Frame) {
	model, effort, err := m.resolveModelChoice(frame.Model, frame.Effort)
	if err != nil {
		m.cfg.Audit.Record(AuditEntry{
			Action:       "session.set_model",
			SessionRowID: frame.SessionRowID,
			ClientIP:     frame.ClientIP,
			Reason:       agentserver.AgentRejectModelNotAllowed,
		})
		m.SendFrame(agentserver.Frame{
			Type:         agentserver.FrameError,
			Error:        agentserver.AgentRejectModelNotAllowed,
			Received:     frame.Type,
			SessionRowID: frame.SessionRowID,
			Message:      "模型或推理强度不在这台电脑的清单里",
		})
		return
	}
	m.mu.Lock()
	if sess, ok := m.sessions[frame.SessionRowID]; ok && sess.state != stateExited {
		sess.pendingSwitch = true
		sess.pendingModel = model
		sess.pendingEffort = effort
	}
	m.mu.Unlock()
	// 应答恒回（包括行不存在/已退出：只校验、只回应，服务器据此收敛行）。
	m.SendFrame(agentserver.Frame{
		Type:         agentserver.FrameSessionModelResult,
		RequestID:    frame.RequestID,
		SessionRowID: frame.SessionRowID,
		Model:        model,
		Effort:       effort,
	})
}

// triggerRelaunchLocked 记下重启计划并关旧进程 stdin（调用方持 m.mu）：
// 会话状态转 spawning（此后的 message.send 进队列，首条 result 后放行），
// 看门狗在 grace 到点后 Kill 迟迟不退出的旧进程。返回旧进程供锁外关 stdin。
func (m *SessionManager) triggerRelaunchLocked(sess *managedSession, frame agentserver.Frame) *claudeProcess {
	old := sess.proc
	sess.relaunch = &relaunchPlan{text: frame.Text}
	sess.state = stateSpawning
	if old == nil {
		return nil
	}
	go m.watchRelaunchExit(old)
	return old
}

// watchRelaunchExit 是重启的看门狗：旧进程在 grace 内退出就结束；到点仍
// 活着则 Kill（可能留半行，监视器本就容忍半行）。
func (m *SessionManager) watchRelaunchExit(p *claudeProcess) {
	grace := m.relaunchGrace()
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-p.Wait():
	case <-timer.C:
		_ = p.Kill()
	}
}

// relaunchGrace 取等旧进程退出的上限（配置测试缝优先）。
func (m *SessionManager) relaunchGrace() time.Duration {
	if m.cfg.RelaunchExitGrace > 0 {
		return m.cfg.RelaunchExitGrace
	}
	return DefaultRelaunchExitGrace
}

// awaitOldExit 等旧 OS 进程真正退出（票 58 的单写者保证）：事件通道关闭
// 可能先于进程退出发生；不 Wait 就 spawn 会有两个进程写同一 transcript。
// 到 grace 仍未退出则 Kill，再最多等 2 秒。
func (m *SessionManager) awaitOldExit(p *claudeProcess) {
	if p == nil {
		return
	}
	grace := m.relaunchGrace()
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-p.Wait():
		return
	case <-timer.C:
	}
	_ = p.Kill()
	select {
	case <-p.Wait():
	case <-time.After(2 * time.Second):
	}
}

// relaunchSession 带最新 pending 取值原地 --resume 重启（票 58，plan §3.2
// 第 4 步）：先等旧进程退出，再按 claudeArgs("resume") + --model/--effort
// + 安全参数 spawn；保留 known/sentPrompts/queue/“本对话内不再询问”，复位
// 与旧进程绑定的状态；上报 spawning、重开监视器、把触发消息作为首条输入。
// spawn 失败回 spawn_failed 并走原正常收尾（删会话、上报 exited）。
func (m *SessionManager) relaunchSession(sess *managedSession, plan *relaunchPlan, oldProc *claudeProcess) {
	m.awaitOldExit(oldProc)

	m.mu.Lock()
	rowID := sess.rowID
	sid := sess.claudeSID
	cwd := sess.cwd
	model := sess.pendingModel
	effort := sess.pendingEffort
	m.mu.Unlock()

	sec, err := buildSecuritySpawn(m.cfg.Security)
	if err != nil {
		m.cfg.Log.Warn("failed to build security spawn args for relaunch", "row_id", rowID, "err", err)
		m.failRelaunch(sess, "spawn_failed")
		return
	}
	args := claudeArgs("resume", sid)
	args = append(args, modelArgs(model, effort)...)
	if sec != nil {
		args = append(args, sec.args...)
	}
	env := buildClaudeEnv(os.Environ(), m.cfg.Security.EnvAllow)
	spawnOpts := []ClaudeSpawnOption{WithEnv(env)}
	if sec != nil && sec.tempDir != "" {
		spawnOpts = append(spawnOpts, WithCleanup(sec.cleanup))
	}
	proc, err := spawnClaude(context.Background(), m.cfg.ClaudePath, cwd, args, spawnOpts...)
	if err != nil {
		if sec != nil {
			sec.cleanup()
		}
		m.cfg.Log.Warn("failed to relaunch claude after model switch", "row_id", rowID, "err", err)
		m.failRelaunch(sess, "spawn_failed")
		return
	}

	m.mu.Lock()
	if m.sessions[rowID] != sess {
		// 收尾/停止路径已经把会话移走：新进程没有主人，直接杀掉。
		m.mu.Unlock()
		_ = proc.Kill()
		return
	}
	sess.proc = proc
	sess.model = model
	sess.effort = effort
	// 只清掉本次消费的取值：spawn 期间又到达的 set_model（更晚的 pending）
	// 保留，下一轮再切。
	if sess.pendingModel == model && sess.pendingEffort == effort {
		sess.pendingSwitch = false
		sess.pendingModel = ""
		sess.pendingEffort = ""
	}
	sess.exiting = false
	sess.stopRequested = false
	sess.stopMarkerSeen = false
	sess.awaitingFirstInput = false
	sess.suppressReplay = false
	sess.suppressedUserTexts = nil
	sess.perms = nil
	sess.deltas = nil
	sess.state = stateSpawning
	m.mu.Unlock()

	m.reportState(sess, stateSpawning)
	m.startWatch(sess)
	go m.runSession(sess, plan.text)
}

// failRelaunch 处理重启 spawn 失败（plan §3.5）：审计 + 回 spawn_failed
// （received=message.send，触发重启的那条消息回显“未送达”），然后走原正常
// 收尾——删会话、清记忆、上报 exited。行上的取值不变，用户可重发或再切换。
func (m *SessionManager) failRelaunch(sess *managedSession, code string) {
	m.mu.Lock()
	rowID := sess.rowID
	sid := sess.claudeSID
	removed := m.sessions[rowID] == sess
	if removed {
		delete(m.sessions, rowID)
	}
	sess.state = stateExited
	sess.pendingSwitch = false
	sess.relaunch = nil
	m.mu.Unlock()
	if !removed {
		return
	}
	m.cfg.Audit.Record(AuditEntry{
		Action:       "session.set_model",
		SessionRowID: rowID,
		Reason:       code,
	})
	m.SendFrame(agentserver.Frame{
		Type:         agentserver.FrameError,
		Error:        code,
		Received:     agentserver.FrameMessageSend,
		SessionRowID: rowID,
	})
	m.remembered.clear(rowID)
	m.reportStateByID(rowID, sid, stateExited)
}
