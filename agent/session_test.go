// 会话管理的用例（票 02，BDD）：start 全链路（spawn→init→上传→result→
// idle）、白名单拒绝、并发上限、steering 并入、spawning 窗口排队、resume
// 同 id 与 fork 新 id、stop 打断、进程崩溃上报 exited、未知会话回错误。
// 全部跑假 claude 子进程（TestMain 编译的 claudefake），不碰真 claude。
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

// startSession 经 session.start 指令开一个会话（白名单目录、预分配 sid）。
func startSession(t *testing.T, m *SessionManager, folder, rowID, sid, firstMessage string) {
	t.Helper()
	m.HandleCommand(agentserver.Frame{
		Type:            agentserver.FrameSessionStart,
		SessionRowID:    rowID,
		ClaudeSessionID: sid,
		Cwd:             folder,
		Text:            firstMessage,
	})
}

// startOf 取测试白名单里的目录。
func startOf(m *SessionManager) string { return m.cfg.Folders[0] }

// start 全链路：spawning→running（init 记 sid）→上传（回显、文本、result
// 摘要按事件次序分批到达——回显即时合帧、结果随轮边界合帧）→idle。
func TestSessionStart_FullTurnUploadsAndIdle(t *testing.T) {
	m, up := newTestManager(t, nil)
	startSession(t, m, startOf(m), "row-1", "sid-1", "第一条消息")

	frames := up.awaitFrames(t, 5)
	require.Equal(t, agentserver.FrameSessionState, frames[0].Type, "第一帧是 spawning 状态")
	assert.Equal(t, agentserver.SessionStateSpawning, frames[0].State)
	assert.Equal(t, agentserver.FrameSessionState, frames[1].Type, "init 之后是 running 状态")
	assert.Equal(t, agentserver.SessionStateRunning, frames[1].State)
	assert.Equal(t, "sid-1", frames[1].ClaudeSessionID, "running 帧携带会话键")

	// 汇总全部上传帧的消息：次序应为 user 回显 → assistant 文本 → system
	// result 摘要（回显即时合帧，其余随轮边界合帧，spec 的按轮合帧）。
	var uploaded []agentserver.IncomingMessage
	for i := range frames {
		f := frames[i]
		if f.Type != agentserver.FrameMessagesAppend {
			continue
		}
		assert.Equal(t, "row-1", f.ClaudeSessionID, "上传帧挂会话行 ID（票 01 契约）")
		uploaded = append(uploaded, f.Messages...)
	}
	require.Len(t, uploaded, 3)
	assert.Equal(t, "user", uploaded[0].Role)
	assert.Equal(t, "第一条消息", uploaded[0].Text, "stdin 回显是 web 发出消息的回流")
	assert.Equal(t, "assistant", uploaded[1].Role)
	assert.Equal(t, "PONG", uploaded[1].Text)
	assert.Equal(t, "system", uploaded[2].Role)
	assert.Contains(t, uploaded[2].Text, "success", "result 以 system 摘要透出轮边界")
	for _, msg := range uploaded {
		assert.NotEmpty(t, msg.CreatedAt, "上传消息带 created_at")
		assert.NotZero(t, msg.Seq, "上传消息带批内序号")
	}

	// 轮边界之后会话 idle。
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateIdle {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "result 之后应上报 idle")
}

// 白名单外目录拒绝：回 error 帧，不 spawn（spec 3 决策 6）。
func TestSessionStart_RejectsCwdOutsideWhitelist(t *testing.T) {
	m, up := newTestManager(t, nil)
	startSession(t, m, `D:/not-in-whitelist`, "row-1", "sid-1", "第一条")

	frames := up.awaitFrames(t, 1)
	require.Len(t, frames, 1, "不应有任何状态帧")
	assert.Equal(t, agentserver.FrameError, frames[0].Type)
	assert.Equal(t, "folder_not_allowed", frames[0].Error)
	assert.Equal(t, 0, m.Count(), "白名单外不 spawn")
}

// 子树放行（票 12，spec 增补 III 决策 17）：白名单条目是“目录及其全部
// 子目录”——根的直接子目录可以 spawn，判定与服务端共用同一纯函数。
func TestSessionStart_AllowsCwdUnderWhitelistSubtree(t *testing.T) {
	m, up := newTestManager(t, nil)
	sub := filepath.Join(startOf(m), "subproj")
	require.NoError(t, os.MkdirAll(sub, 0o755))

	startSession(t, m, sub, "row-sub", "sid-sub", "子目录第一条")
	// spawn 成功才有 spawning 状态帧（拒绝时只有 error 帧）。
	frames := up.awaitFrames(t, 1)
	assert.Equal(t, agentserver.FrameSessionState, frames[0].Type, "白名单根的子树内目录放行 spawn")
	assert.Equal(t, agentserver.SessionStateSpawning, frames[0].State)
}

// 子树判定的分隔符边界：cwd 与白名单根只有公共前缀（root+"2"）不是子树，
// 照旧拒绝——前缀必须收在分隔符边界上（票 12 验收用例）。
func TestSessionStart_RejectsCwdOnPrefixBoundary(t *testing.T) {
	m, up := newTestManager(t, nil)
	startSession(t, m, startOf(m)+"2", "row-x", "sid-x", "越界")

	frames := up.awaitFrames(t, 1)
	require.Len(t, frames, 1, "不应有任何状态帧")
	assert.Equal(t, agentserver.FrameError, frames[0].Type)
	assert.Equal(t, "folder_not_allowed", frames[0].Error, "root2 与根只有公共前缀，不在子树内")
	assert.Equal(t, 0, m.Count(), "边界外不 spawn")
}

// 并发上限：超过 --max-sessions 回 error，不 spawn。
func TestSessionStart_MaxSessionsLimit(t *testing.T) {
	m, up := newTestManager(t, func(c *SessionConfig) { c.MaxSessions = 1 })
	folder := startOf(m)
	startSession(t, m, folder, "row-1", "sid-1", "第一条")
	require.Eventually(t, func() bool { return m.Count() == 1 }, 5*time.Second, 10*time.Millisecond)

	startSession(t, m, folder, "row-2", "sid-2", "第二条")
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameError && f.Error == "session_limit" {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "超限的 start 应回 session_limit 错误")
	assert.Equal(t, 1, m.Count())
}

// steering：运行中的 message.send 直写 stdin，被并入当前轮——两条消息
// 只有一条 result（research EXP-midturn 的语义）。
func TestSessionMessageSend_SteeringMergesIntoTurn(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_DELAY_MS", "1200")
	t.Setenv("FAKE_CLAUDE_REPLY", "MERGED")
	m, up := newTestManager(t, nil)
	startSession(t, m, startOf(m), "row-1", "sid-1", "第一条")

	// 等 init（running）后、result 之前发第二条（steering 窗口）。
	up.awaitFrames(t, 2)
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateRunning {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameMessageSend, SessionRowID: "row-1", Text: "steering 消息",
	})

	// 一轮结束：两条回显、一条 result（system 角色恰好一条）。
	ok := assert.Eventually(t, func() bool {
		idle := false
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateIdle {
				idle = true
			}
		}
		if !idle {
			return false
		}
		replays, results := 0, 0
		for _, g := range up.snapshot() {
			for _, msg := range g.Messages {
				if msg.Role == "user" && msg.Text == "steering 消息" {
					replays++
				}
				if msg.Role == "system" && strings.Contains(msg.Text, "success") {
					results++
				}
			}
		}
		return replays == 1 && results == 1
	}, 10*time.Second, 20*time.Millisecond)
	dump := ""
	for _, f := range up.snapshot() {
		dump += f.Type + "/" + f.State + " ["
		for _, msg := range f.Messages {
			dump += msg.Role + ":" + msg.Text + "  "
		}
		dump += "]\n"
	}
	if !ok {
		t.Log("frames:\n" + dump)
	}
	require.True(t, ok, "steering 消息应并入同一轮（一条 result）\nframes:\n%s", dump)
}

// spawning 窗口排队：首条 result 前到达的 message.send 在 result 后放行，
// 开新一轮（队列只在“等待首条 result”的窗口使用，spec 3 决策 5）。
func TestSessionMessageSend_QueuedDuringSpawningWindow(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_INIT_DELAY_MS", "900")
	t.Setenv("FAKE_CLAUDE_DELAY_MS", "300")
	m, up := newTestManager(t, nil)
	t.Cleanup(func() {
		dump := ""
		for _, f := range up.snapshot() {
			dump += f.Type + "/" + f.State + " ["
			for _, msg := range f.Messages {
				dump += msg.Role + ":" + msg.Text + "  "
			}
			dump += "]\n"
		}
		t.Log("frames:\n" + dump)
	})
	startSession(t, m, startOf(m), "row-1", "sid-1", "第一条")
	// 立即再发一条：此时大概率还在 spawning（首条 init 未到）。
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameMessageSend, SessionRowID: "row-1", Text: "排队消息",
	})

	// 两轮各一条 result；排队消息的回显出现在第一轮之后的帧里。
	require.Eventually(t, func() bool {
		results := 0
		for _, f := range up.snapshot() {
			for _, msg := range f.Messages {
				if msg.Role == "system" && strings.Contains(msg.Text, "success") {
					results++
				}
			}
		}
		return results == 2
	}, 10*time.Second, 20*time.Millisecond, "排队消息应在 result 后开新一轮（共两条 result）")
	found := false
	for _, f := range up.snapshot() {
		for _, msg := range f.Messages {
			if msg.Role == "user" && msg.Text == "排队消息" {
				found = true
			}
		}
	}
	if !found {
		dump := ""
		for _, f := range up.snapshot() {
			dump += f.Type + "/" + f.State + " ["
			for _, msg := range f.Messages {
				dump += msg.Role + ":" + msg.Text + "  "
			}
			dump += "]\n"
		}
		t.Log("frames:\n" + dump)
	}
	assert.True(t, found, "排队消息最终应被发送并回显")
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateIdle {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)
}

// resume：原地续开 sid 不变；分叉续开新 sid 落到会话状态帧（ADR-0014）。
func TestSessionResume_SameIDAndForkNewID(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)

	// 原地续开：init 的 session_id 即 --resume 的 sid。
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-r",
		ClaudeSessionID: "orig-sid", Cwd: folder, Text: "继续",
	})
	up.awaitFrames(t, 2)
	assert.Equal(t, "orig-sid", up.snapshot()[1].ClaudeSessionID, "原地续开会话键不变")

	// 分叉续开：--fork-session 生成新 sid，running 帧携带新键。带首条
	// 消息——CLI 在首条消息前不输出（research 第 1 节）。
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-f",
		ClaudeSessionID: "orig-sid-2", Cwd: folder, Fork: true, Text: "分叉后续聊",
	})
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.SessionRowID == "row-f" && f.Type == agentserver.FrameSessionState &&
				f.State == agentserver.SessionStateRunning {
				return f.ClaudeSessionID != "" && f.ClaudeSessionID != "orig-sid-2"
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "分叉续开应上报新会话键")
}

// 票 15 实测回归（红灯记录见 session.go）：服务端的 session.resume 不带
// Text（web 分叉续开只是“接管会话”，第一条消息由用户随后从工作台发出），
// 而 CLI 在首条 stdin 行之前不输出（research 第 1 节）——spawning 窗口因
// 此不会自然结束，这期间到达的第一条 message.send 若排队（队列只在
// result 边界放行）就永远等不到 result，消息凭空消失。契约：无首条消息
// 的 resume/fork 会话在 spawning 窗口内收到的第一条 message.send 就是第
// 一轮的输入，直写。
func TestSessionResume_WithoutFirstMessage_TakesFirstSendAsInput(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_DELAY_MS", "300")
	m, up := newTestManager(t, nil)
	folder := startOf(m)

	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-f15",
		ClaudeSessionID: "orig-sid-15", Cwd: folder, Fork: true, // 不带 Text
	})
	// 紧随其后（仍在 spawning 窗口）的第一条用户消息。
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameMessageSend, SessionRowID: "row-f15", Text: "分叉后的第一句话",
	})

	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			for _, msg := range f.Messages {
				if msg.Role == "user" && msg.Text == "分叉后的第一句话" {
					return true
				}
			}
		}
		return false
	}, 10*time.Second, 20*time.Millisecond, "第一条消息应作为分叉会话的首轮输入被送达（不得排队吞掉）")

	// 轮正常收尾：result 落库、会话转 idle（web 端收发闭环）。
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.SessionRowID == "row-f15" && f.Type == agentserver.FrameSessionState &&
				f.State == agentserver.SessionStateIdle {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "首轮结束后应上报 idle")
}

// session.stop：interrupt 并关 stdin → 进程退出 → 上报 exited（web 可 resume）。
func TestSessionStop_InterruptsAndExits(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_DELAY_MS", "1200")
	m, up := newTestManager(t, nil)
	startSession(t, m, startOf(m), "row-1", "sid-1", "第一条")
	up.awaitFrames(t, 2)

	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameSessionStop, SessionRowID: "row-1"})
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateExited {
				return true
			}
		}
		return false
	}, 10*time.Second, 10*time.Millisecond, "stop 后应上报 exited")
	assert.Equal(t, 0, m.Count(), "退出后释放本地句柄")

	// 票 39（evidence 规则）：假 claude 未被打断形态收尾（无打断痕迹），
	// success 的轮次结束行不得被停止请求改写成“已停止”——只请求未生效的
	// result 原样保留。
	turnEnds := turnEndLines(up.snapshot(), "row-1")
	require.Len(t, turnEnds, 1, "应恰好一条轮次结束行，实际：%v", turnEnds)
	assert.Contains(t, turnEnds[0], "success", "未生效的停止不得改写 success 轮次结束行")
	assert.NotContains(t, turnEnds[0], "已停止")
}

// 进程崩溃（启动即死）：上报 exited，会话释放。
func TestSessionCrash_ReportsExited(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_CRASH_MS", "100")
	m, up := newTestManager(t, nil)
	startSession(t, m, startOf(m), "row-1", "sid-1", "第一条")

	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateExited {
				return true
			}
		}
		return false
	}, 10*time.Second, 10*time.Millisecond, "崩溃应上报 exited")
	assert.Equal(t, 0, m.Count())
}

// 未知会话的 message.send：回 unknown_session。session.stop 例外（票 60）：
// 行上没有存活进程按“已经结束”收——只上报 session.state exited（行 ID 与
// 会话键用帧里的值），不再回错误帧，服务器据此把空闲行收敛成已结束。
func TestSessionCommands_UnknownSessionErrors(t *testing.T) {
	m, up := newTestManager(t, nil)
	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameMessageSend, SessionRowID: "ghost", Text: "hi"})
	frames := up.awaitFrames(t, 1)
	assert.Equal(t, agentserver.FrameError, frames[0].Type)
	assert.Equal(t, "unknown_session", frames[0].Error)

	m.HandleCommand(agentserver.Frame{
		Type:            agentserver.FrameSessionStop,
		SessionRowID:    "ghost",
		ClaudeSessionID: "ghost-sid",
	})
	frames = up.awaitFrames(t, 2)
	assert.Equal(t, agentserver.FrameSessionState, frames[1].Type)
	assert.Equal(t, agentserver.SessionStateExited, frames[1].State)
	assert.Equal(t, "ghost", frames[1].SessionRowID)
	assert.Equal(t, "ghost-sid", frames[1].ClaudeSessionID, "会话键用帧里的值")
	for _, f := range frames[1:] {
		assert.NotEqual(t, agentserver.FrameError, f.Type, "无存活进程的 stop 不再回错误帧")
	}
}

// 重连重报：AnnounceStates 把现存会话状态再上报一遍（服务器下线误标后
// 由重连纠正）。
func TestSessionManager_AnnounceStates(t *testing.T) {
	m, up := newTestManager(t, nil)
	startSession(t, m, startOf(m), "row-1", "sid-1", "第一条")
	up.awaitFrames(t, 4) // 等首轮走完（idle）

	before := len(up.snapshot())
	m.AnnounceStates()
	frames := up.awaitFrames(t, before+1)
	last := frames[len(frames)-1]
	assert.Equal(t, agentserver.FrameSessionState, last.Type)
	assert.Equal(t, "row-1", last.SessionRowID)
	assert.Equal(t, "sid-1", last.ClaudeSessionID)
	assert.Equal(t, agentserver.SessionStateIdle, last.State)
}

// spawn 失败（可执行文件不存在）：占位释放并回错误帧，不占并发名额。
func TestSessionStart_SpawnFailureReleasesSlot(t *testing.T) {
	m, up := newTestManager(t, func(c *SessionConfig) { c.ClaudePath = "definitely-not-exists-xyz" })
	startSession(t, m, startOf(m), "row-1", "sid-1", "第一条")

	frames := up.awaitFrames(t, 1)
	assert.Equal(t, "spawn_failed", frames[0].Error)
	assert.Equal(t, 0, m.Count(), "spawn 失败应释放占位")
}

// —— 票 10 场景 C：发送到已退出会话的自动续开 ——

// 自动续开全链路（票 10 场景 C）：进程退出（stop 收尾）后再发
// message.send，按帧上的 cwd 原地 --resume 重启进程并投递——整轮
// spawning→running→回显落库→result→idle 照常走，消息不再凭空消失。
func TestSessionMessageSend_AutoResumesExitedSession(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	startSession(t, m, folder, "row-1", "sid-1", "第一条")
	up.awaitFrames(t, 2) // spawning + running

	// 第一轮走完（idle），随后 stop 让进程退出、句柄释放。
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)
	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameSessionStop, SessionRowID: "row-1"})
	waitForState(t, up, agentserver.SessionStateExited, 10*time.Second)
	require.Equal(t, 0, m.Count(), "退出后本地无存活会话")

	// 服务器对已退出会话转发 message.send（帧带 cwd，票 10 场景 C）。
	m.HandleCommand(agentserver.Frame{
		Type:            agentserver.FrameMessageSend,
		SessionRowID:    "row-1",
		ClaudeSessionID: "sid-1",
		Cwd:             folder,
		Text:            "续聊消息",
	})

	// 自动续开：新一轮 spawning→running，回显与整轮照常上传，最后 idle。
	waitForState(t, up, agentserver.SessionStateSpawning, 10*time.Second)
	waitForState(t, up, agentserver.SessionStateRunning, 10*time.Second)
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type != agentserver.FrameMessagesAppend || f.ClaudeSessionID != "row-1" {
				continue
			}
			for _, msg := range f.Messages {
				if msg.Role == "user" && msg.Text == "续聊消息" {
					return true
				}
			}
		}
		return false
	}, 10*time.Second, 10*time.Millisecond, "续开后的消息经回放落库")
	require.Equal(t, 1, m.Count(), "续开占用一个会话名额")
	waitForState(t, up, "idle", 10*time.Second)
}

// 自动续开的边界：cwd 缺失（旧服务器帧）回 unknown_session（语义不变）；
// cwd 在白名单外回 folder_not_allowed（具体代码比 unknown_session 可排障）。
func TestSessionMessageSend_AutoResumeBoundaries(t *testing.T) {
	m, up := newTestManager(t, nil)

	// cwd 缺失：维持 unknown_session（向后兼容）。
	m.HandleCommand(agentserver.Frame{
		Type:            agentserver.FrameMessageSend,
		SessionRowID:    "row-x",
		ClaudeSessionID: "sid-x",
		Text:            "hi",
	})
	frames := up.awaitFrames(t, 1)
	assert.Equal(t, "unknown_session", frames[0].Error)
	assert.Equal(t, 0, m.Count())

	// cwd 在白名单外：folder_not_allowed，不 spawn。
	m.HandleCommand(agentserver.Frame{
		Type:            agentserver.FrameMessageSend,
		SessionRowID:    "row-x",
		ClaudeSessionID: "sid-x",
		Cwd:             `D:/not-in-whitelist`,
		Text:            "hi",
	})
	frames = up.awaitFrames(t, 2)
	assert.Equal(t, "folder_not_allowed", frames[1].Error)
	assert.Equal(t, 0, m.Count())
}

// waitForState 等上游出现过某个状态帧。
func waitForState(t *testing.T, up *fakeUpstream, state string, timeout time.Duration) {
	t.Helper()
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == state {
				return true
			}
		}
		return false
	}, timeout, 10*time.Millisecond, "应出现 %s 状态帧", state)
}
