// 切换模型/推理强度的用例（票 58）：会话内切换的“下一轮生效”状态机——
// 正在跑的轮次不受影响、下一条消息触发重启、旧进程退出后才 spawn 新进程、
// 队列/known/“本对话内不再询问”保留、看门狗 Kill 不收敛的旧进程、spawn
// 失败走原收尾、stop 取消重启、重启前的新取值生效。全部用假 CLI 与参数
// 日志（FAKE_CLAUDE_ARGS_LOG），不碰真 claude。
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// modelTestManager 构造带参数日志的会话管理器（Models 段默认为零值 =
// 内置三档 + 四档推理强度）。
func modelTestManager(t *testing.T, models ModelsConfig, mutate func(*SessionConfig)) (*SessionManager, *fakeUpstream, string) {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "args.log")
	t.Setenv("FAKE_CLAUDE_ARGS_LOG", logPath)
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Models = models
		if mutate != nil {
			mutate(c)
		}
	})
	return m, up, logPath
}

// readArgsLines 读参数日志（文件不存在 = nil）。
func readArgsLines(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		require.NoError(t, err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// awaitIdleCount 等至少 n 次 idle 状态上报（重启后是第二次 idle）。
func awaitIdleCount(t *testing.T, up *fakeUpstream, n int) []agentserver.Frame {
	t.Helper()
	require.Eventually(t, func() bool {
		count := 0
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateIdle {
				count++
			}
		}
		return count >= n
	}, 5*time.Second, 10*time.Millisecond, "应至少有 %d 次 idle", n)
	return up.snapshot()
}

// awaitModelResult 等一次 session.model_result（按 request_id）。
func awaitModelResult(t *testing.T, up *fakeUpstream, requestID string) agentserver.Frame {
	t.Helper()
	var got agentserver.Frame
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionModelResult && f.RequestID == requestID {
				got = f
				return true
			}
		}
		return false
	}, 3*time.Second, 10*time.Millisecond, "应收到 session.model_result")
	return got
}

// awaitErrorCode 等一帧指定错误码的错误帧。
func awaitErrorCode(t *testing.T, up *fakeUpstream, code string) agentserver.Frame {
	t.Helper()
	var got agentserver.Frame
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameError && f.Error == code {
				got = f
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "应收到 error %s", code)
	return got
}

// stateFrames 取快照里的会话状态序列。
func stateFrames(frames []agentserver.Frame) []string {
	var out []string
	for _, f := range frames {
		if f.Type == agentserver.FrameSessionState {
			out = append(out, f.State)
		}
	}
	return out
}

// startModelSession 发一条 session.start。
func startModelSession(m *SessionManager, rowID, sid, text, model, effort string) {
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionStart, SessionRowID: rowID, ClaudeSessionID: sid,
		Cwd: m.cfg.Folders[0], Text: text, Model: model, Effort: effort,
	})
}

// sendSetModel 发一条 session.set_model。
func sendSetModel(m *SessionManager, rowID, requestID, model, effort string) {
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionSetModel, SessionRowID: rowID,
		Model: model, Effort: effort, RequestID: requestID,
	})
}

// sendMessageFrame 发一条 message.send（cwd 用白名单目录）。
func sendMessageFrame(m *SessionManager, rowID, text string) {
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameMessageSend, SessionRowID: rowID,
		Cwd: m.cfg.Folders[0], Text: text,
	})
}

// TestSpawnModelArgs 新建会话的参数：选档位/强度带上 --model/--effort；
// 选“默认”两个都不带；清单外在 spawn 前被拒且不占名额。
func TestSpawnModelArgs(t *testing.T) {
	t.Run("tier and effort", func(t *testing.T) {
		m, up, logPath := modelTestManager(t, ModelsConfig{}, nil)
		startModelSession(m, "row-a", "sid-a", "第一条", "sonnet", "high")
		awaitIdleCount(t, up, 1)
		lines := readArgsLines(t, logPath)
		require.Len(t, lines, 1)
		assert.Contains(t, lines[0], "--session-id sid-a")
		assert.Contains(t, lines[0], "--model sonnet")
		assert.Contains(t, lines[0], "--effort high")
	})

	t.Run("no choice omits both", func(t *testing.T) {
		// 网页选“默认”时不传 model（走 models.default；为空则不带 --model）。
		m, up, logPath := modelTestManager(t, ModelsConfig{}, nil)
		startModelSession(m, "row-b", "sid-b", "第一条", "", "")
		awaitIdleCount(t, up, 1)
		lines := readArgsLines(t, logPath)
		require.Len(t, lines, 1)
		assert.NotContains(t, lines[0], "--model")
		assert.NotContains(t, lines[0], "--effort")
	})

	t.Run("not in list rejected before spawn", func(t *testing.T) {
		m, up, logPath := modelTestManager(t, ModelsConfig{}, nil)
		startModelSession(m, "row-c", "sid-c", "第一条", "gpt-9", "high")
		frame := awaitErrorCode(t, up, agentserver.AgentRejectModelNotAllowed)
		assert.Equal(t, "row-c", frame.SessionRowID)
		assert.Empty(t, readArgsLines(t, logPath), "清单外不得 spawn")
		assert.Equal(t, 0, m.Count(), "不占并发名额")
		// 名额没被占：换一个合法会话可以起来。
		startModelSession(m, "row-d", "sid-d", "第二条", "sonnet", "")
		awaitIdleCount(t, up, 1)
	})
}

// TestSetModelWhileRunningDoesNotRestart 轮次进行中切换：应答已回、当前轮
// 照常走完、不重启（参数日志仍只有一行）。
func TestSetModelWhileRunningDoesNotRestart(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_DELAY_MS", "400")
	m, up, logPath := modelTestManager(t, ModelsConfig{}, nil)
	startModelSession(m, "row-run", "sid-run", "第一轮", "sonnet", "high")
	sendSetModel(m, "row-run", "req-run", "opus", "low")

	res := awaitModelResult(t, up, "req-run")
	assert.Equal(t, "opus", res.Model)
	assert.Equal(t, "low", res.Effort)

	frames := awaitIdleCount(t, up, 1)
	assert.Contains(t, uploadedTextsOfRow(frames, "row-run"), "PONG", "当前轮照常走完")
	assert.Len(t, readArgsLines(t, logPath), 1, "切换本身不重启进程")
	assert.NotContains(t, stateFrames(frames), agentserver.SessionStateExited)
}

// TestSetModelNextMessageRelaunches 下一条消息触发原地重启：旧进程退出后
// 以 --resume <sid> --model X --effort Y 重启、无 --session-id；状态帧
// spawning→running→idle、全程无 exited；known 与“本对话内不再询问”保留。
func TestSetModelNextMessageRelaunches(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", "uuid-stable")
	m, up, logPath := modelTestManager(t, ModelsConfig{}, nil)
	startModelSession(m, "row-sw", "sid-sw", "第一轮", "sonnet", "high")
	awaitIdleCount(t, up, 1)

	m.remembered.add("row-sw", "Bash")
	sendSetModel(m, "row-sw", "req-sw", "opus", "low")
	awaitModelResult(t, up, "req-sw")
	time.Sleep(50 * time.Millisecond)
	require.Len(t, readArgsLines(t, logPath), 1, "应答后不立即重启")

	sendMessageFrame(m, "row-sw", "第二轮")
	frames := awaitIdleCount(t, up, 2)

	lines := readArgsLines(t, logPath)
	require.Len(t, lines, 2)
	assert.Contains(t, lines[1], "--resume sid-sw")
	assert.Contains(t, lines[1], "--model opus")
	assert.Contains(t, lines[1], "--effort low")
	assert.NotContains(t, lines[1], "--session-id", "重启续用同一会话键")
	assert.Contains(t, uploadedTextsOfRow(frames, "row-sw"), "第二轮")
	assert.NotContains(t, stateFrames(frames), agentserver.SessionStateExited,
		"换模型不是对话结束，不得上报 exited")

	m.mu.Lock()
	sess := m.sessions["row-sw"]
	known := 0
	if sess != nil {
		known = len(sess.known)
	}
	m.mu.Unlock()
	require.NotNil(t, sess)
	assert.NotZero(t, known, "known（同一份 transcript 的行身份）应保留")
	assert.True(t, m.remembered.has("row-sw", "Bash"), "“本对话内不再询问”跨重启保留")
	assert.Equal(t, 1, m.Count())
}

// TestRelaunchQueueReleasedAfterFirstResult 重启窗口内到达的第二条消息：
// 排队，首条 result 后放行（与自动续开同一语义）。
func TestRelaunchQueueReleasedAfterFirstResult(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_IGNORE_EOF", "1")
	m, up, logPath := modelTestManager(t, ModelsConfig{}, func(c *SessionConfig) {
		c.RelaunchExitGrace = 200 * time.Millisecond
	})
	startModelSession(m, "row-q", "sid-q", "第一轮", "sonnet", "")
	awaitIdleCount(t, up, 1)
	sendSetModel(m, "row-q", "req-q", "opus", "")
	awaitModelResult(t, up, "req-q")

	sendMessageFrame(m, "row-q", "重启首条")
	sendMessageFrame(m, "row-q", "排队第二条")
	// 重启首条一轮、放行的排队消息再一轮：等第三次 idle 才能断言两条都上传。
	frames := awaitIdleCount(t, up, 3)

	texts := uploadedTextsOfRow(frames, "row-q")
	assert.Contains(t, texts, "重启首条")
	assert.Contains(t, texts, "排队第二条", "重启窗口内排队的消息在首条 result 后放行")
	require.Len(t, readArgsLines(t, logPath), 2)
}

// TestRelaunchKillsStuckOldProcess 关 stdin 后旧进程不退出：看门狗到点
// Kill，重启照常完成。
func TestRelaunchKillsStuckOldProcess(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_IGNORE_EOF", "1")
	m, up, logPath := modelTestManager(t, ModelsConfig{}, func(c *SessionConfig) {
		c.RelaunchExitGrace = 30 * time.Millisecond
	})
	startModelSession(m, "row-k", "sid-k", "第一轮", "sonnet", "")
	awaitIdleCount(t, up, 1)
	sendSetModel(m, "row-k", "req-k", "haiku", "medium")
	awaitModelResult(t, up, "req-k")

	sendMessageFrame(m, "row-k", "下一轮")
	awaitIdleCount(t, up, 2)
	lines := readArgsLines(t, logPath)
	require.Len(t, lines, 2)
	assert.Contains(t, lines[1], "--model haiku")
	assert.Contains(t, lines[1], "--effort medium")
}

// TestRelaunchSpawnFailureEndsSession 重启 spawn 失败：回 spawn_failed、
// 会话删除、上报 exited、记忆清空（行上的取值不变——用户可重发/再切）。
func TestRelaunchSpawnFailureEndsSession(t *testing.T) {
	m, up, logPath := modelTestManager(t, ModelsConfig{}, nil)
	startModelSession(m, "row-f", "sid-f", "第一轮", "sonnet", "")
	awaitIdleCount(t, up, 1)
	m.remembered.add("row-f", "Bash")
	sendSetModel(m, "row-f", "req-f", "opus", "")
	awaitModelResult(t, up, "req-f")

	// 测试缝：把可执行文件换成不存在的路径（重启 spawn 必失败）。
	m.cfg.ClaudePath = filepath.Join(t.TempDir(), "missing-claude")
	sendMessageFrame(m, "row-f", "下一轮")

	frame := awaitErrorCode(t, up, agentserver.AgentRejectSpawnFailed)
	assert.Equal(t, "row-f", frame.SessionRowID)
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateExited {
				return true
			}
		}
		return false
	}, 3*time.Second, 10*time.Millisecond, "失败后走原收尾（exited）")
	require.Eventually(t, func() bool { return m.Count() == 0 }, time.Second, 10*time.Millisecond)
	assert.False(t, m.remembered.has("row-f", "Bash"), "对话结束时记忆失效")
	assert.Len(t, readArgsLines(t, logPath), 1, "失败的一次没有 spawn 成功")
}

// TestRelaunchCancelledByStop 用户停止命中待重启会话：不重启、走原退出。
func TestRelaunchCancelledByStop(t *testing.T) {
	m, up, logPath := modelTestManager(t, ModelsConfig{}, nil)
	startModelSession(m, "row-s", "sid-s", "第一轮", "sonnet", "")
	awaitIdleCount(t, up, 1)
	sendSetModel(m, "row-s", "req-s", "opus", "")
	awaitModelResult(t, up, "req-s")

	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameSessionStop, SessionRowID: "row-s", ClaudeSessionID: "sid-s"})
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateExited {
				return true
			}
		}
		return false
	}, 3*time.Second, 10*time.Millisecond, "stop 后正常退出")
	assert.Len(t, readArgsLines(t, logPath), 1, "用户要停，不再重启")
	assert.Equal(t, 0, m.Count())
}

// TestRelaunchUsesLatestPending 重启前收到第二个 set_model：以最新取值为准。
func TestRelaunchUsesLatestPending(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_IGNORE_EOF", "1")
	m, up, logPath := modelTestManager(t, ModelsConfig{}, func(c *SessionConfig) {
		c.RelaunchExitGrace = 200 * time.Millisecond
	})
	startModelSession(m, "row-l", "sid-l", "第一轮", "sonnet", "")
	awaitIdleCount(t, up, 1)
	sendSetModel(m, "row-l", "req-l1", "opus", "low")
	awaitModelResult(t, up, "req-l1")

	sendMessageFrame(m, "row-l", "触发")
	sendSetModel(m, "row-l", "req-l2", "haiku", "max")
	awaitModelResult(t, up, "req-l2")

	awaitIdleCount(t, up, 2)
	lines := readArgsLines(t, logPath)
	require.Len(t, lines, 2)
	assert.Contains(t, lines[1], "--model haiku", "以最新 pending 重启")
	assert.Contains(t, lines[1], "--effort max")
}

// TestSetModelNoSessionStillReplies 行没有存活会话：只校验、只回应（服务器
// 据此收敛行）；清单外的取值回 model_not_allowed。
func TestSetModelNoSessionStillReplies(t *testing.T) {
	m, up, _ := modelTestManager(t, ModelsConfig{}, nil)
	sendSetModel(m, "row-none", "req-none", "sonnet", "high")
	res := awaitModelResult(t, up, "req-none")
	assert.Equal(t, "row-none", res.SessionRowID)
	assert.Equal(t, "sonnet", res.Model)
	assert.Equal(t, "high", res.Effort)

	sendSetModel(m, "row-none", "req-bad", "nope", "")
	frame := awaitErrorCode(t, up, agentserver.AgentRejectModelNotAllowed)
	assert.Equal(t, "row-none", frame.SessionRowID)
}

// TestSetModelDefaultDisabled include_default=false 时 default 被拒。
func TestSetModelDefaultDisabled(t *testing.T) {
	no := false
	m, up, _ := modelTestManager(t, ModelsConfig{IncludeDefault: &no}, nil)
	sendSetModel(m, "row-x", "req-x", agentserver.ModelDefault, "")
	awaitErrorCode(t, up, agentserver.AgentRejectModelNotAllowed)
}
