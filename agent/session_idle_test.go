// 空闲自动退场的用例（票 75 阶段 B，TDD）：一轮 result 后空闲到点关 stdin
// 让进程干净退出、收尾的 exited 帧带 reason=idle；新消息重置计时（原窗口
// 到点不退场，由新一轮的 result 重新计时）；权限未决不退场；配置 0 关闭；
// 进行中的一轮绝不触发；用户点结束优先于空闲计时（exited 不带 reason）。
// 计时用注入的假时钟确定性推进（clock.Fake），不靠真实等待。
package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/clock"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// stateFramesOfRow 取某会话行的全部指定状态帧（同一行多轮 idle 的计数用）。
func stateFramesOfRow(frames []agentserver.Frame, rowID, state string) []agentserver.Frame {
	var out []agentserver.Frame
	for _, f := range frames {
		if f.Type == agentserver.FrameSessionState && f.SessionRowID == rowID && f.State == state {
			out = append(out, f)
		}
	}
	return out
}

// exitedFramesOfRow 取某会话行的全部 exited 帧。
func exitedFramesOfRow(frames []agentserver.Frame, rowID string) []agentserver.Frame {
	return stateFramesOfRow(frames, rowID, agentserver.SessionStateExited)
}

// hasExitedWithReason 报告该行是否出现过带指定 reason 的 exited 帧。
func hasExitedWithReason(frames []agentserver.Frame, rowID, reason string) bool {
	for _, f := range exitedFramesOfRow(frames, rowID) {
		if f.Reason == reason {
			return true
		}
	}
	return false
}

// idleSessionOf 取指定行的托管会话（白盒）。
func idleSessionOf(t *testing.T, m *SessionManager, rowID string) *managedSession {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.sessions[rowID]
	require.NotNil(t, sess, "会话应仍在托管中")
	return sess
}

// ①空闲到点：关 stdin、进程干净退出（exit 0，research §7）、收尾上报的
// exited 帧带 reason=idle、本地句柄释放。
func TestSessionIdleExit_ClosesStdinAndReportsIdleReason(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Clock = clk
		c.IdleExit = 2 * time.Minute
	})
	startSession(t, m, startOf(m), "row-1", "sid-1", "第一条")
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)

	sess := idleSessionOf(t, m, "row-1")
	clk.Advance(2*time.Minute + time.Second)

	require.Eventually(t, func() bool {
		return hasExitedWithReason(up.snapshot(), "row-1", agentserver.SessionExitReasonIdle)
	}, 10*time.Second, 10*time.Millisecond, "空闲到点应上报 exited 且 reason=idle")
	select {
	case <-sess.proc.Wait():
	default:
		t.Fatal("空闲退场后进程应已退出")
	}
	assert.NoError(t, sess.proc.ExitError(), "result 后关 stdin 进程应干净退出（exit 0，research §7）")
	assert.Equal(t, 0, m.Count(), "退出后释放本地句柄")
}

// ②新消息重置计时：原窗口到点时不退场（消息已把会话带回 running），新一轮
// result 之后的窗口到点才退场。
func TestSessionIdleExit_NewMessageResetsTimer(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Clock = clk
		c.IdleExit = 2 * time.Minute
	})
	startSession(t, m, startOf(m), "row-1", "sid-1", "第一条")
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)

	// 半程来一条新消息：会话回 running，下一轮 result 起重新计时。
	clk.Advance(time.Minute)
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameMessageSend, SessionRowID: "row-1", Text: "第二条",
	})
	// 原窗口（第一次 result 起算 2 分钟）到点：不得退场。
	clk.Advance(time.Minute + 5*time.Second)
	require.Never(t, func() bool {
		return len(exitedFramesOfRow(up.snapshot(), "row-1")) > 0
	}, 200*time.Millisecond, 10*time.Millisecond, "原窗口到点时新消息已重置计时，不得退场")

	// 新一轮收尾（第二次 idle）→ 新窗口到点 → 退场。
	require.Eventually(t, func() bool {
		return len(stateFramesOfRow(up.snapshot(), "row-1", agentserver.SessionStateIdle)) >= 2
	}, 10*time.Second, 10*time.Millisecond, "第二条消息的轮次应照常收尾")
	clk.Advance(2*time.Minute + 5*time.Second)
	require.Eventually(t, func() bool {
		return hasExitedWithReason(up.snapshot(), "row-1", agentserver.SessionExitReasonIdle)
	}, 10*time.Second, 10*time.Millisecond, "新一轮之后的空闲到点应退场")
}

// ③权限未决不退场：看门狗到点复核时发现还有等用户的权限确认即弃权；权限
// 决策到达后的下一个干净窗口才退场（那会废弃这一轮——绝不发生）。
func TestSessionIdleExit_PendingPermissionBlocksExit(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Clock = clk
		c.IdleExit = time.Minute
	})
	startSession(t, m, startOf(m), "row-1", "sid-1", "第一条")
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)

	// 白盒摆出“权限未决”的现场：真实路径里权限未决时不会有 result，这里是
	// 看门狗到点复核分支的确定性驱动。
	m.mu.Lock()
	sess := m.sessions["row-1"]
	sess.perms = map[string]chan agentserver.Frame{"call-1": make(chan agentserver.Frame, 1)}
	m.mu.Unlock()

	clk.Advance(2 * time.Minute) // 越过原窗口
	require.Never(t, func() bool {
		return len(exitedFramesOfRow(up.snapshot(), "row-1")) > 0
	}, 200*time.Millisecond, 10*time.Millisecond, "权限未决时到点不得退场")

	// 决策到达（未决清空）→ 下一条消息开新一轮 → 干净的轮边界重新计时。
	m.mu.Lock()
	sess.perms = nil
	m.mu.Unlock()
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameMessageSend, SessionRowID: "row-1", Text: "再跑一轮",
	})
	require.Eventually(t, func() bool {
		return len(stateFramesOfRow(up.snapshot(), "row-1", agentserver.SessionStateIdle)) >= 2
	}, 10*time.Second, 10*time.Millisecond)
	clk.Advance(2 * time.Minute)
	require.Eventually(t, func() bool {
		return hasExitedWithReason(up.snapshot(), "row-1", agentserver.SessionExitReasonIdle)
	}, 10*time.Second, 10*time.Millisecond, "下一个干净窗口到点应退场")
}

// ④配置 0（sessions.idle_exit_minutes: 0）关闭该功能：任意推进时钟都不退场，
// 进程保持常驻（既有行为）。
func TestSessionIdleExit_DisabledByZeroConfig(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Clock = clk
		c.IdleExit = 0 // SessionConfig 零值 = 关闭（配置面默认在 loadConfig 落）
	})
	startSession(t, m, startOf(m), "row-1", "sid-1", "第一条")
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)

	sess := idleSessionOf(t, m, "row-1")
	clk.Advance(10 * time.Hour)
	require.Never(t, func() bool {
		return len(exitedFramesOfRow(up.snapshot(), "row-1")) > 0
	}, 200*time.Millisecond, 10*time.Millisecond, "配置关闭时不得退场")
	select {
	case <-sess.proc.Wait():
		t.Fatal("配置关闭时进程应保持常驻")
	default:
	}
	assert.Equal(t, 1, m.Count())
}

// ⑤进行中的一轮绝不触发：计时只在 result 之后启动——轮在跑时把时钟推穿
// 任何“窗口”都不退场，轮照常收尾；result 之后的空闲到点才退。
func TestSessionIdleExit_NeverDuringRunningTurn(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_DELAY_MS", "1500") // 拉长本轮，制造确定的 running 窗口
	clk := clock.NewFake(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Clock = clk
		c.IdleExit = time.Minute
	})
	startSession(t, m, startOf(m), "row-1", "sid-1", "第一条")
	waitForState(t, up, agentserver.SessionStateRunning, 10*time.Second)

	clk.Advance(10 * time.Hour) // 轮在跑：没有任何计时在场，推穿也不退场
	require.Never(t, func() bool {
		return len(exitedFramesOfRow(up.snapshot(), "row-1")) > 0
	}, 200*time.Millisecond, 10*time.Millisecond, "进行中的一轮不得触发退场")

	// 轮照常收尾；result 之后的新窗口到点才退场。
	require.Eventually(t, func() bool {
		return len(stateFramesOfRow(up.snapshot(), "row-1", agentserver.SessionStateIdle)) >= 1
	}, 10*time.Second, 10*time.Millisecond, "被推穿时钟的轮应照常收尾")
	clk.Advance(time.Minute + time.Second)
	require.Eventually(t, func() bool {
		return hasExitedWithReason(up.snapshot(), "row-1", agentserver.SessionExitReasonIdle)
	}, 10*time.Second, 10*time.Millisecond, "result 之后的空闲到点才退场")
}

// ⑥用户点结束优先于空闲计时：stop 之后收尾的 exited 不带 reason（行收敛
// 已结束的老语义）；挂起的空闲计时作废，不再产出 reason=idle 的帧。
func TestSessionIdleExit_UserStopBeatsIdleTimer(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Clock = clk
		c.IdleExit = time.Minute
	})
	startSession(t, m, startOf(m), "row-1", "sid-1", "第一条")
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)

	clk.Advance(30 * time.Second) // 半程点结束
	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameSessionStop, SessionRowID: "row-1"})
	require.Eventually(t, func() bool {
		return len(exitedFramesOfRow(up.snapshot(), "row-1")) > 0
	}, 10*time.Second, 10*time.Millisecond, "stop 应照常让进程退出并上报 exited")
	assert.False(t, hasExitedWithReason(up.snapshot(), "row-1", agentserver.SessionExitReasonIdle),
		"用户点结束的 exited 不得带 reason=idle")

	// 挂起的计时已作废：把窗口推穿也不产生 reason=idle 的帧。
	clk.Advance(2 * time.Minute)
	require.Never(t, func() bool {
		return hasExitedWithReason(up.snapshot(), "row-1", agentserver.SessionExitReasonIdle)
	}, 200*time.Millisecond, 10*time.Millisecond, "作废的空闲计时不得再退场")
	assert.Equal(t, 0, m.Count())
}

// ⑦退场前置条件的白盒表：干净的 idle 轮间与“等首条输入”的 spawning 才允许
// 退场——排空中、队列有消息、权限未决、停止在途、待重启计划、上下文已旧、
// 其他状态都不允许。
func TestIdleExitReadyLocked(t *testing.T) {
	m, _ := newTestManager(t, nil)
	entry, _ := m.registerFollow("row-1", "sid-1", "C:/w")

	cases := []struct {
		name string
		want bool
		mut  func(sess *managedSession)
	}{
		{"干净 idle：允许", true, func(*managedSession) {}},
		{"等首条输入的 spawning：允许（票 75 审查，最能空闲的进程）", true, func(s *managedSession) {
			s.state = stateSpawning
			s.awaitingFirstInput = true
		}},
		{"等首条输入但队列有消息：不允许", false, func(s *managedSession) {
			s.state = stateSpawning
			s.awaitingFirstInput = true
			s.queue = []string{"排队"}
		}},
		{"running：进行中的轮不允许", false, func(s *managedSession) { s.state = stateRunning }},
		{"带首条消息的 spawning：不允许", false, func(s *managedSession) {
			s.state = stateSpawning
			s.awaitingFirstInput = false
		}},
		{"退场/排空中：不允许", false, func(s *managedSession) { s.exiting = true }},
		{"权限未决：不允许", false, func(s *managedSession) {
			s.perms = map[string]chan agentserver.Frame{"call-1": make(chan agentserver.Frame, 1)}
		}},
		{"停止请求在途：不允许", false, func(s *managedSession) { s.stopRequested = true }},
		{"待执行的换模型重启：不允许", false, func(s *managedSession) { s.pendingSwitch = true }},
		{"重启计划在途：不允许", false, func(s *managedSession) { s.relaunch = &relaunchPlan{text: "x"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := &managedSession{
				rowID: "row-1", claudeSID: "sid-1", state: stateIdle,
				proc:  tailStubProc(make(chan claudeEvent)),
				known: entry.known,
			}
			tc.mut(sess)
			m.mu.Lock()
			defer m.mu.Unlock()
			assert.Equal(t, tc.want, m.idleExitReadyLocked(sess))
		})
	}

	// 上下文已旧（跟随条目标记）：下一条消息要走重启，不允许退场。
	t.Run("上下文已旧：不允许", func(t *testing.T) {
		m.mu.Lock()
		entry.staleContext = true
		m.mu.Unlock()
		t.Cleanup(func() {
			m.mu.Lock()
			entry.staleContext = false
			m.mu.Unlock()
		})
		sess := &managedSession{rowID: "row-1", claudeSID: "sid-1", state: stateIdle, known: entry.known}
		m.mu.Lock()
		defer m.mu.Unlock()
		assert.False(t, m.idleExitReadyLocked(sess))
	})
}

// ⑧退场窗口内来消息：看门狗已关 stdin、进程还没真正退出（IGNORE_EOF 拉长
// 窗口）、收尾还没跑——这条消息不得写必死的 stdin（send_failed），而是按
// “无存活进程”自动续开并送达。
func TestSessionIdleExit_SendDuringExitWindowAutoResumes(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_IGNORE_EOF", "1") // stdin 关了也不退：窗口被拉长到确定可见
	clk := clock.NewFake(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Clock = clk
		c.IdleExit = time.Minute
		c.RelaunchExitGrace = 300 * time.Millisecond // 等旧进程退出的上限（Kill 兜底）
	})
	folder := startOf(m)
	startSession(t, m, folder, "row-1", "sid-1", "第一条")
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)

	clk.Advance(time.Minute + time.Second) // 看门狗到点：stdin 已关，进程还活着
	require.Never(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameError && f.Error == "send_failed" {
				return true
			}
		}
		return false
	}, 200*time.Millisecond, 10*time.Millisecond, "退场到点本身不得产生 send_failed")

	// 窗口内来消息：自动续开而不是失败。
	m.HandleCommand(agentserver.Frame{
		Type:            agentserver.FrameMessageSend,
		SessionRowID:    "row-1",
		ClaudeSessionID: "sid-1",
		Cwd:             folder,
		Text:            "退场窗口内的消息",
	})

	require.Never(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameError && f.Error == "send_failed" {
				return true
			}
		}
		return false
	}, 500*time.Millisecond, 10*time.Millisecond, "退场窗口内的消息不得回 send_failed")
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type != agentserver.FrameMessagesAppend || f.ClaudeSessionID != "row-1" {
				continue
			}
			for _, msg := range f.Messages {
				if msg.Role == "user" && msg.Text == "退场窗口内的消息" {
					return true
				}
			}
		}
		return false
	}, 10*time.Second, 10*time.Millisecond, "窗口内的消息应经自动续开送达")
	waitForState(t, up, agentserver.SessionStateRunning, 10*time.Second)
}

// ⑨无首条消息的 resume/fork（“复制一份继续/在电脑上继续”）停在 spawning 等
// 第一条输入——最能空闲的进程，同样参与空闲退场（上报带 reason=idle）。
func TestSessionIdleExit_ResumeWithoutFirstMessageExitsIdle(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Clock = clk
		c.IdleExit = time.Minute
	})
	m.HandleCommand(agentserver.Frame{
		Type:            agentserver.FrameSessionResume,
		SessionRowID:    "row-r75",
		ClaudeSessionID: "sid-r75",
		Cwd:             startOf(m), // 不带 Text：等第一条输入
	})
	up.awaitFrames(t, 1) // spawning

	clk.Advance(time.Minute + time.Second)
	require.Eventually(t, func() bool {
		return hasExitedWithReason(up.snapshot(), "row-r75", agentserver.SessionExitReasonIdle)
	}, 10*time.Second, 10*time.Millisecond, "等首条输入的 spawning 空闲到点应退场且 reason=idle")
	assert.Equal(t, 0, m.Count(), "退出后释放本地句柄")
}

// ⑩等首条输入的窗口里来了消息：计时让位——消息开首轮，原窗口到点不退场，
// 首轮 result 之后的空闲到点才退。
func TestSessionIdleExit_FirstInputCancelsSpawningTimer(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Clock = clk
		c.IdleExit = time.Minute
	})
	m.HandleCommand(agentserver.Frame{
		Type:            agentserver.FrameSessionResume,
		SessionRowID:    "row-f75",
		ClaudeSessionID: "sid-f75",
		Cwd:             startOf(m), // 不带 Text
	})
	up.awaitFrames(t, 1) // spawning

	clk.Advance(30 * time.Second) // 半程来第一条消息
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameMessageSend, SessionRowID: "row-f75", Text: "分叉后的第一句话",
	})
	clk.Advance(time.Minute + time.Second) // 原窗口（spawn 起算）到点
	require.Never(t, func() bool {
		return len(exitedFramesOfRow(up.snapshot(), "row-f75")) > 0
	}, 200*time.Millisecond, 10*time.Millisecond, "首条输入已把计时让位，原窗口到点不得退场")

	require.Eventually(t, func() bool {
		return len(stateFramesOfRow(up.snapshot(), "row-f75", agentserver.SessionStateIdle)) >= 1
	}, 10*time.Second, 10*time.Millisecond, "首轮应照常收尾")
	clk.Advance(time.Minute + time.Second)
	require.Eventually(t, func() bool {
		return hasExitedWithReason(up.snapshot(), "row-f75", agentserver.SessionExitReasonIdle)
	}, 10*time.Second, 10*time.Millisecond, "首轮之后的空闲到点才退场")
}

// ⑪换模型重启复位退场定性（票 75 审查）：relaunchSession 复用会话对象时
// 必须清掉残留的 exitReason、作废挂起的计时（idleGen 前进）——重启后的进
// 程日后退出不得带上旧进程的 reason（比如崩溃收尾被误标成空闲退场）。
func TestSessionIdleExit_RelaunchResetsExitQualification(t *testing.T) {
	m, _ := newTestManager(t, nil)
	folder := startOf(m)
	sess := &managedSession{
		rowID: "row-rl", claudeSID: "sid-rl", state: stateIdle,
		proc:       tailStubProc(make(chan claudeEvent)), // done 已关：awaitOldExit 立即返回
		cwd:        folder,
		known:      map[string]bool{},
		exitReason: agentserver.SessionExitReasonIdle, // 模拟老进程残留的定性
		idleGen:    5,
		relaunch:   &relaunchPlan{text: "切换模型后的消息"},
	}
	m.mu.Lock()
	m.sessions["row-rl"] = sess
	m.mu.Unlock()

	m.relaunchSession(sess, sess.relaunch, sess.proc)

	m.mu.Lock()
	defer m.mu.Unlock()
	assert.Equal(t, "", sess.exitReason, "重启必须复位退场定性")
	assert.Equal(t, 6, sess.idleGen, "重启必须作废挂起的空闲计时（代次前进）")
}

// ⑫重启换进程后旧计时弃权：老计时到点时进程已换新（gen/proc 都对不上）
// 即弃权，不产生任何 exited；新进程自己的计时到点才退（带 reason=idle）。
func TestSessionIdleExit_OldTimerWaivedAfterRelaunch(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Clock = clk
		c.IdleExit = 10 * time.Minute
	})
	folder := startOf(m)
	startSession(t, m, folder, "row-1", "sid-1", "第一条")
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)

	clk.Advance(5 * time.Minute) // 老窗口半程切模型 + 发消息 → 原地重启
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionSetModel, SessionRowID: "row-1", Model: "opus",
	})
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameMessageSend, SessionRowID: "row-1", Text: "换模型后继续",
	})

	// 老计时（deadline = t0+10min）到点：进程已换新，弃权。
	clk.Advance(5 * time.Minute)
	require.Never(t, func() bool {
		return len(exitedFramesOfRow(up.snapshot(), "row-1")) > 0
	}, 200*time.Millisecond, 10*time.Millisecond, "旧计时对换新后的进程没有发言权")

	// 新一轮收尾后的新计时到点：正常退场。
	require.Eventually(t, func() bool {
		return len(stateFramesOfRow(up.snapshot(), "row-1", agentserver.SessionStateIdle)) >= 2
	}, 10*time.Second, 10*time.Millisecond)
	clk.Advance(10*time.Minute + time.Second)
	require.Eventually(t, func() bool {
		return hasExitedWithReason(up.snapshot(), "row-1", agentserver.SessionExitReasonIdle)
	}, 10*time.Second, 10*time.Millisecond, "新进程自己的空闲到点应退场")
}

// ⑬计时到点前进程先退出：看门狗经 proc.Wait() 分支弃权，不得给这次退出
// 定性（崩溃/被杀的 exited 不带 reason）。用 Kill 制造确定性的“先退出”
// ——FAKE_CLAUDE_CRASH_MS 的崩溃点在首个 result 之前，那时计时还不存在。
func TestSessionIdleExit_ProcessExitBeforeDeadlineWaivesTimer(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Clock = clk
		c.IdleExit = time.Minute
	})
	startSession(t, m, startOf(m), "row-1", "sid-1", "第一条")
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)

	sess := idleSessionOf(t, m, "row-1")
	_ = sess.proc.Kill() // 计时挂起期间进程先死（崩溃/被杀的确定性形态）
	require.Eventually(t, func() bool {
		return len(exitedFramesOfRow(up.snapshot(), "row-1")) > 0
	}, 10*time.Second, 10*time.Millisecond, "进程退出应照常收尾上报 exited")

	clk.Advance(2 * time.Minute) // 原窗口到点：计时已弃权
	assert.False(t, hasExitedWithReason(up.snapshot(), "row-1", agentserver.SessionExitReasonIdle),
		"先于计时退出的进程不得被定性为空闲退场")
}
