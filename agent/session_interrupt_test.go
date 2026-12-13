// session.interrupt 的代理侧用例（票 21，spec 决策 33，BDD）：running 会话
// interrupt → claude 打断当前轮（打断痕迹 + error result 照常落库）→ 状态
// 收敛 idle → **进程保留**：本地句柄不释放、从未上报 exited，下一条消息
// 不再 spawn（零启动成本）且正常回复。与 session.stop 的行为区分（stop =
// Interrupt+CloseStdin → 进程退出上报 exited）由 TestSessionStop_*
// 既有用例对照钉住。
package main

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// spawningCount 数快照里的 spawning 状态帧数（“不再 spawn”的断言用）。
func spawningCount(frames []agentserver.Frame) int {
	n := 0
	for _, f := range frames {
		if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateSpawning {
			n++
		}
	}
	return n
}

// 全链路（票 21 验收）：interrupt 只打断当前轮，进程保留可继续。
func TestSessionInterrupt_StopsTurnKeepsProcessAlive(t *testing.T) {
	// INTERRUPT_ABORT 让假 claude 复刻 research 第 7 节的打断形态：系统注入
	// 打断痕迹 + result error_during_execution，进程保持存活；长 delay 给
	// interrupt 留出“轮进行中”的窗口。
	t.Setenv("FAKE_CLAUDE_INTERRUPT_ABORT", "1")
	t.Setenv("FAKE_CLAUDE_DELAY_MS", "1500")
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	startSession(t, m, folder, "row-1", "sid-1", "慢轮消息")

	waitForState(t, up, agentserver.SessionStateRunning, 10*time.Second)
	m.HandleCommand(agentserver.Frame{
		Type:            agentserver.FrameSessionInterrupt,
		SessionRowID:    "row-1",
		ClaudeSessionID: "sid-1",
	})

	// claude 吐打断 result：轮边界照常推进，状态收敛 idle。
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)

	// 打断痕迹落库：系统注入的 user 文本与 error result 的 system 摘要
	// （web 端消息流可见“已打断”痕迹，票 21 验收）。
	var traceUser, resultSummary bool
	for _, f := range up.snapshot() {
		if f.Type != agentserver.FrameMessagesAppend || f.ClaudeSessionID != "row-1" {
			continue
		}
		for _, msg := range f.Messages {
			if msg.Role == "user" && strings.Contains(msg.Text, "Request interrupted") {
				traceUser = true
			}
			if msg.Role == "system" && strings.Contains(msg.Text, "error_during_execution") {
				resultSummary = true
			}
		}
	}
	assert.True(t, traceUser, "打断痕迹应随 messages.append 上传（系统注入的 user 文本）")
	assert.True(t, resultSummary, "error result 应以 system 摘要透出轮边界")

	// 进程保留：本地句柄未释放，全程从未上报 exited（stop 路径两者都会发生）。
	assert.Equal(t, 1, m.Count(), "interrupt 不杀进程：本地句柄应保留")
	for _, f := range up.snapshot() {
		if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateExited {
			t.Fatalf("interrupt 不应上报 exited（进程保留）：帧 %+#v", f)
		}
	}

	// 下一条消息零启动成本：不再 spawn（无新 spawning 帧），回复照常落库。
	spawnsBefore := spawningCount(up.snapshot())
	m.HandleCommand(agentserver.Frame{
		Type:            agentserver.FrameMessageSend,
		SessionRowID:    "row-1",
		ClaudeSessionID: "sid-1",
		Cwd:             folder,
		Text:            "打断后续聊",
	})
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type != agentserver.FrameMessagesAppend || f.ClaudeSessionID != "row-1" {
				continue
			}
			for _, msg := range f.Messages {
				if msg.Role == "user" && msg.Text == "打断后续聊" {
					return true
				}
				// 打断后的同一进程里，下一轮的回复（假 claude 的固定回复）。
				if msg.Role == "assistant" && msg.Text == "PONG" {
					return true
				}
			}
		}
		return false
	}, 10*time.Second, 10*time.Millisecond, "打断后的会话应继续可聊（进程保留，不 spawn）")
	assert.Equal(t, spawnsBefore, spawningCount(up.snapshot()),
		"续聊不应出现新的 spawning 帧（零启动成本，票 21 验收）")
}

// 幂等（票 21）：已 idle 再点（重复 interrupt）无害——无错误帧、进程仍
// 存活可继续接消息（claude 对空闲进程 Interrupt 无害，research 第 7 节）。
func TestSessionInterrupt_IdleRepeatIsHarmless(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_INTERRUPT_ABORT", "1")
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	startSession(t, m, folder, "row-1", "sid-1", "第一条")
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)

	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameSessionInterrupt, SessionRowID: "row-1"})
	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameSessionInterrupt, SessionRowID: "row-1"})

	// 无错误帧（idle 会话不是 unknown_session），进程仍存活——继续发消息
	// 有回音即证明。
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameError {
				return false
			}
		}
		return true
	}, 2*time.Second, 10*time.Millisecond, "空闲会话的 interrupt 不应产生错误帧")
	m.HandleCommand(agentserver.Frame{
		Type:            agentserver.FrameMessageSend,
		SessionRowID:    "row-1",
		ClaudeSessionID: "sid-1",
		Cwd:             folder,
		Text:            "还在吗",
	})
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type != agentserver.FrameMessagesAppend || f.ClaudeSessionID != "row-1" {
				continue
			}
			for _, msg := range f.Messages {
				if msg.Role == "assistant" && msg.Text == "PONG" {
					return true
				}
			}
		}
		return false
	}, 10*time.Second, 10*time.Millisecond, "重复 interrupt 后进程应仍可继续接消息")
	assert.Equal(t, 1, m.Count())
}

// 未知会话：回 unknown_session（与 stop 同口径，服务器侧只记日志）。
func TestSessionInterrupt_UnknownSessionErrors(t *testing.T) {
	m, up := newTestManager(t, nil)
	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameSessionInterrupt, SessionRowID: "ghost"})
	frames := up.awaitFrames(t, 1)
	assert.Equal(t, agentserver.FrameError, frames[0].Type)
	assert.Equal(t, "unknown_session", frames[0].Error)
}
