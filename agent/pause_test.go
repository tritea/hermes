// 本地急停（票 23，BDD）：哨兵文件的创建/清除/判定，与会话管理器的入口
// 门禁——哨兵激活时 session.start / session.resume / message.send 全部拒绝
// （agent_paused），运行中的会话被打断；哨兵清除后指令恢复放行。
package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// TestPauseFileLifecycle 哨兵文件生命周期：不存在→创建（激活）→删除（解除）。
func TestPauseFileLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "paused")
	assert.False(t, PauseActive(path), "无哨兵=未急停")
	assert.NoError(t, RemovePauseFile(path), "清除不存在的哨兵不算错误")

	require.NoError(t, CreatePauseFile(path))
	assert.True(t, PauseActive(path))
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	require.NoError(t, RemovePauseFile(path))
	assert.False(t, PauseActive(path))
}

// TestSession_PausedRejectsRemoteCommands 哨兵激活时远程指令全部拒绝：
// start/resume/send 都回 agent_paused，不 spawn、不占名额；stop/interrupt
// 是安全操作，永远放行（急停语义：随时能停）。
func TestSession_PausedRejectsRemoteCommands(t *testing.T) {
	pauseFile := filepath.Join(t.TempDir(), "paused")
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Security.PauseFile = pauseFile
	})
	folder := startOf(m)

	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionStart, SessionRowID: "row-p", ClaudeSessionID: "sid-p", Cwd: folder,
	})
	up.awaitFrames(t, 1) // 正常路径：spawning 上报
	require.Equal(t, 1, m.Count())

	require.NoError(t, CreatePauseFile(pauseFile))
	require.True(t, m.PauseCheck(), "哨兵存在即急停")

	for _, typ := range []string{
		agentserver.FrameSessionStart, agentserver.FrameSessionResume, agentserver.FrameMessageSend,
	} {
		before := len(up.snapshot())
		m.HandleCommand(agentserver.Frame{Type: typ, SessionRowID: "row-p", ClaudeSessionID: "sid-p", Cwd: folder})
		frames := up.awaitFrames(t, before+1)
		last := frames[len(frames)-1]
		assert.Equal(t, agentserver.FrameError, last.Type, "%s 应被急停拒绝", typ)
		assert.Equal(t, "agent_paused", last.Error)
		assert.Equal(t, typ, last.Received)
	}
	assert.Equal(t, 1, m.Count(), "急停不改变会话名额")

	// 清除哨兵：指令恢复放行（send 继续投给存活的 claude 进程，不产生新帧）。
	require.NoError(t, RemovePauseFile(pauseFile))
	require.False(t, m.PauseCheck())
	before := len(up.snapshot())
	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameMessageSend, SessionRowID: "row-p", Text: "继续"})
	assert.Never(t, func() bool {
		frames := up.snapshot()
		if len(frames) <= before {
			return false
		}
		for _, f := range frames[before:] {
			if f.Type == agentserver.FrameError && f.Error == "agent_paused" {
				return true
			}
		}
		return false
	}, 600*time.Millisecond, 50*time.Millisecond, "解除急停后 message.send 不再被拒")
}

// TestSession_PauseWatcherInterrupts 在运行的会话中途出现哨兵：轻量轮询
// 察觉后打断运行中会话（audit 记 pause.activated），后续指令被拒。
func TestSession_PauseWatcherInterrupts(t *testing.T) {
	pauseFile := filepath.Join(t.TempDir(), "paused")
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	audit, err := OpenAuditLog(auditPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = audit.Close() })

	m, _ := newTestManager(t, func(c *SessionConfig) {
		c.Security.PauseFile = pauseFile
		c.Audit = audit
	})
	folder := startOf(m)
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionStart, SessionRowID: "row-w", ClaudeSessionID: "sid-w", Cwd: folder, Text: "跑起来",
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.WatchPause(ctx, 10*time.Millisecond)

	require.NoError(t, CreatePauseFile(pauseFile))
	require.Eventually(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.paused
	}, 3*time.Second, 10*time.Millisecond, "轮询应察觉哨兵并置急停")

	assert.Eventually(t, func() bool {
		entries := readAuditActions(t, auditPath)
		return len(entries) > 0 && entries[len(entries)-1] == "pause.activated"
	}, 3*time.Second, 10*time.Millisecond, "急停激活要进本机审计")
}

// TestSessionPause_InterruptedTurnYieldsStoppedLine 急停打断的轮走“已停止”
// 证据链（票 39）：急停打断 running 会话 → CLI 的打断标记被抑制、轮次结束
// 行是白话“已停止”形态。急停与 stop/interrupt 共用同一个标签（刻意简化，
// 见 stopmarker.go）。
func TestSessionPause_InterruptedTurnYieldsStoppedLine(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_INTERRUPT_ABORT", "1")
	t.Setenv("FAKE_CLAUDE_DELAY_MS", "1200")
	pauseFile := filepath.Join(t.TempDir(), "paused")
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Security.PauseFile = pauseFile
	})
	folder := startOf(m)
	startSession(t, m, folder, "row-pause", "sid-1", "慢轮消息")
	waitForState(t, up, agentserver.SessionStateRunning, 10*time.Second)

	require.NoError(t, CreatePauseFile(pauseFile))
	require.True(t, m.PauseCheck(), "哨兵存在即急停")
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)

	assert.NotContains(t, uploadedUserTexts(up.snapshot(), "row-pause"),
		"[Request interrupted by user]", "打断标记不上传（票 39）")
	turnEnds := turnEndLines(up.snapshot(), "row-pause")
	require.Len(t, turnEnds, 1, "应恰好一条轮次结束行，实际：%v", turnEnds)
	assert.Regexp(t, `^本轮结束（已停止，\d+ 轮，耗时 \d+\.\ds）$`, turnEnds[0],
		"急停打断的轮走“已停止”白话形态")
}

// TestSession_ModeOffRejectsRemote mode=off 拒绝一切远程指令（票 23）：
// start/resume/send 回 mode_off；stop（安全操作）照常处理。
func TestSession_ModeOffRejectsRemote(t *testing.T) {
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Security.Mode = SecurityModeOff
	})
	folder := startOf(m)

	for _, typ := range []string{
		agentserver.FrameSessionStart, agentserver.FrameSessionResume, agentserver.FrameMessageSend,
	} {
		m.HandleCommand(agentserver.Frame{Type: typ, SessionRowID: "row-x", ClaudeSessionID: "sid-x", Cwd: folder})
	}
	frames := up.awaitFrames(t, 3)
	for _, f := range frames {
		assert.Equal(t, agentserver.FrameError, f.Type)
		assert.Equal(t, "mode_off", f.Error, "错误码 mode_off 进封闭词汇（api.md）")
	}
	assert.Equal(t, 0, m.Count(), "off 档不 spawn 任何进程")
}

// TestSession_MessageRateLimit 滑动窗口限额（票 23）：session.start 与
// message.send 计数，超限回 rate_limited；负数关闭限额。
func TestSession_MessageRateLimit(t *testing.T) {
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Security.MaxMessagesPerHour = 2
	})

	// 三条 message.send（无 cwd：不会触发自动续开）——前两条耗尽限额
	//（unknown_session 是行查不到，预算照耗），第三条被限额拦下。
	for i := 0; i < 3; i++ {
		m.HandleCommand(agentserver.Frame{
			Type: agentserver.FrameMessageSend, SessionRowID: "row-rate", ClaudeSessionID: "sid-rate",
		})
	}
	frames := up.awaitFrames(t, 3)
	assert.Equal(t, "unknown_session", frames[0].Error)
	assert.Equal(t, "unknown_session", frames[1].Error)
	assert.Equal(t, agentserver.FrameError, frames[2].Type)
	assert.Equal(t, "rate_limited", frames[2].Error, "超限错误码 rate_limited 进封闭词汇")

	// 负数关闭限额（测试逃生门）。
	m2, up2 := newTestManager(t, func(c *SessionConfig) {
		c.Security.MaxMessagesPerHour = -1
	})
	for i := 0; i < 5; i++ {
		m2.HandleCommand(agentserver.Frame{
			Type: agentserver.FrameMessageSend, SessionRowID: "row-rate", ClaudeSessionID: "sid-rate",
		})
	}
	frames2 := up2.awaitFrames(t, 5)
	for _, f := range frames2 {
		assert.NotEqual(t, "rate_limited", f.Error, "负限额=关闭")
	}
}

// TestSession_WhenLocalActiveAllowSkipsGuard when_local_active=allow 关闭
// 票 22 的接管守卫：transcript 刚写过（默认档会拒）也放行接管。
func TestSession_WhenLocalActiveAllowSkipsGuard(t *testing.T) {
	pauseFile := ""
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Security.WhenLocalActive = SecurityLocalAllow
		c.Security.PauseFile = pauseFile
	})
	folder := startOf(m)
	writeTranscript(t, m, folder, "hot-sid", time.Now().Add(-5*time.Second))

	m.HandleCommand(takeoverFrame("row-allow", "hot-sid", folder, false))

	frames := up.awaitFrames(t, 1)
	assert.Equal(t, agentserver.FrameSessionState, frames[0].Type, "allow 档不查 mtime，照常 spawning")

	// 对照组：默认 deny 档（另一管理器）同一情形被拒。
	m2, up2 := newTestManager(t, nil)
	folder2 := startOf(m2)
	writeTranscript(t, m2, folder2, "hot-sid", time.Now().Add(-5*time.Second))
	m2.HandleCommand(takeoverFrame("row-deny", "hot-sid", folder2, false))
	frames2 := up2.awaitFrames(t, 1)
	assert.Equal(t, agentserver.FrameError, frames2[0].Type)
	assert.Equal(t, "session_active_locally", frames2[0].Error)
}
