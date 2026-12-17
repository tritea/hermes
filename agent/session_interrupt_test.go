// session.interrupt / session.stop 的代理侧用例（票 21 spec 决策 33 + 票 39
// spec 决策 47 改写，BDD）：running 会话 interrupt → claude 打断当前轮 →
// 状态收敛 idle → **进程保留**：本地句柄不释放、从未上报 exited，下一条
// 消息不再 spawn（零启动成本）且正常回复。打断痕迹按 evidence 规则处理
// （决策 47）：CLI 的打断标记不再以 user 文本上传（纯标记丢弃、工具打断
// 变体改写为白话），收尾 result 只有带着证据（stopMarkerSeen）才改写成
// 白话“已停止”形态——只请求未生效的 result 原样保留。与 session.stop 的
// 行为区分（stop = Interrupt+CloseStdin → 进程退出上报 exited）由
// TestSessionStop_* 既有用例对照钉住。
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

// uploadedUserTexts 取帧快照里某行 ID 上传的 user 消息文本（白盒断言用；
// 接受帧切片，fakeUpstream 与 scriptUpstream 的快照通用）。
func uploadedUserTexts(frames []agentserver.Frame, rowID string) []string {
	var out []string
	for _, f := range frames {
		if f.Type != agentserver.FrameMessagesAppend || f.ClaudeSessionID != rowID {
			continue
		}
		for _, msg := range f.Messages {
			if msg.Role == "user" {
				out = append(out, msg.Text)
			}
		}
	}
	return out
}

// turnEndLines 取帧快照里某行 ID 上传的轮次结束 system 行（文本含“本轮结
// 束”；接受帧切片，fakeUpstream 与 scriptUpstream 的快照通用）。
func turnEndLines(frames []agentserver.Frame, rowID string) []string {
	var out []string
	for _, f := range frames {
		if f.Type != agentserver.FrameMessagesAppend || f.ClaudeSessionID != rowID {
			continue
		}
		for _, msg := range f.Messages {
			if msg.Role == "system" && strings.Contains(msg.Text, "本轮结束") {
				out = append(out, msg.Text)
			}
		}
	}
	return out
}

// 全链路（票 21 验收 + 票 39 决策 47 改写）：interrupt 只打断当前轮，进程
// 保留可继续。打断痕迹不再以 user 文本上传（CLI 注入的 [Request interrupted
// by user] 被抑制），轮次结束行是“已停止”白话形态（无 error_during_
// execution 诊断）；下一轮的 result 回到 success 形态（标记已随上一个
// result 清除，不跨轮）。
func TestSessionInterrupt_StopsTurnKeepsProcessAlive(t *testing.T) {
	// INTERRUPT_ABORT 让假 claude 复刻 research 第 7 节的打断形态：系统注入
	// 打断标记 + result error_during_execution，进程保持存活；长 delay 给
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

	// 票 39（决策 47，取代票 21 的“打断痕迹以 user 文本上传”）：CLI 注入的
	// 打断标记不上传；轮次结束行是“已停止”白话形态，无 errors 附言。
	for _, f := range up.snapshot() {
		if f.Type != agentserver.FrameMessagesAppend || f.ClaudeSessionID != "row-1" {
			continue
		}
		for _, msg := range f.Messages {
			assert.NotEqual(t, "[Request interrupted by user]", msg.Text,
				"打断标记不得以 user 文本上传（决策 47）")
			assert.NotContains(t, msg.Text, "error_during_execution",
				"CLI 原始诊断不得露出（决策 47）")
		}
	}
	turnEnds := turnEndLines(up.snapshot(), "row-1")
	require.Len(t, turnEnds, 1, "被打断的轮应恰好一条轮次结束行，实际：%v", turnEnds)
	assert.Regexp(t, `^本轮结束（已停止，\d+ 轮，耗时 \d+\.\ds）$`, turnEnds[0],
		"停止收尾的轮次结束行应是“已停止”白话形态（无 errors 附言）")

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

	// 标记卫生（随 result 清除）：下一轮正常结束的 result 回到 success 形态，
	// 不得被上一轮的停止请求误标成“已停止”。
	require.Eventually(t, func() bool {
		for _, text := range turnEndLines(up.snapshot(), "row-1") {
			if strings.Contains(text, "本轮结束（success") {
				return true
			}
		}
		return false
	}, 10*time.Second, 10*time.Millisecond, "下一轮的轮次结束行应是 success 形态（标记不跨轮）")
}

// stop 路径（票 39 决策 47）：session.stop 打断进行中的轮 → 同样出“已停止”
// 轮次结束行、打断标记不上传；随后进程退出上报 exited（web 可 resume）。
func TestSessionStop_YieldsStoppedLine(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_INTERRUPT_ABORT", "1")
	t.Setenv("FAKE_CLAUDE_DELAY_MS", "800")
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	startSession(t, m, folder, "row-stop", "sid-1", "慢轮消息")
	waitForState(t, up, agentserver.SessionStateRunning, 10*time.Second)

	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameSessionStop, SessionRowID: "row-stop"})
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateExited {
				return true
			}
		}
		return false
	}, 10*time.Second, 10*time.Millisecond, "stop 后应上报 exited（被打断的轮跑完才退）")

	for _, f := range up.snapshot() {
		if f.Type != agentserver.FrameMessagesAppend || f.ClaudeSessionID != "row-stop" {
			continue
		}
		for _, msg := range f.Messages {
			assert.NotEqual(t, "[Request interrupted by user]", msg.Text,
				"打断标记不得以 user 文本上传（决策 47）")
		}
	}
	turnEnds := turnEndLines(up.snapshot(), "row-stop")
	require.Len(t, turnEnds, 1, "被打断的轮应恰好一条轮次结束行，实际：%v", turnEnds)
	assert.Regexp(t, `^本轮结束（已停止，\d+ 轮，耗时 \d+\.\ds）$`, turnEnds[0],
		"stop 收尾的轮次结束行应是“已停止”白话形态")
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

// 未生效的停止不改写 result（票 39 evidence 规则的边界）：只有 CLI 的打断
// 痕迹确实到过（证据在场）才改写成“已停止”——只请求未生效（轮早已正常
// 结束/打断没起作用）的 result 原样保留：success 照常，真实错误保留完整
// 原文（票 34 的规则不变）。白盒直连 handleEvent，不跑子进程。
func TestSessionResult_WithoutStopEvidenceKeepsText(t *testing.T) {
	result := func() claudeEvent {
		return claudeEvent{
			Type: "result", Subtype: "error_during_execution", SessionID: "sid-err",
			IsError: true, NumTurns: 2, DurationMS: 12700,
			Errors: []string{"[ ede_diagnostic] result_type=user last_content_type=n/a stop_reason=null"},
		}
	}
	sysTexts := func(t *testing.T, up *fakeUpstream, rowID string) []string {
		t.Helper()
		var texts []string
		for _, f := range up.snapshot() {
			if f.Type != agentserver.FrameMessagesAppend || f.ClaudeSessionID != rowID {
				continue
			}
			for _, msg := range f.Messages {
				if msg.Role == "system" {
					texts = append(texts, msg.Text)
				}
			}
		}
		return texts
	}
	want := "本轮结束（error_during_execution，2 轮，耗时 12.7s）：[ ede_diagnostic] result_type=user last_content_type=n/a stop_reason=null"
	m, up := newTestManager(t, nil)

	// 无停止请求：照旧。
	sess := &managedSession{rowID: "row-err0", known: map[string]bool{}}
	m.handleEvent(sess, result())
	texts := sysTexts(t, up, "row-err0")
	require.Len(t, texts, 1)
	assert.Equal(t, want, texts[0], "无停止请求的 result 照旧带完整 errors 附言")

	// 只请求、无证据（打断没生效）：result 原样保留，不得改写成“已停止”。
	sess = &managedSession{rowID: "row-err1", known: map[string]bool{}}
	m.mu.Lock()
	sess.stopRequested = true
	m.mu.Unlock()
	m.handleEvent(sess, result())
	texts = sysTexts(t, up, "row-err1")
	require.Len(t, texts, 1)
	assert.Equal(t, want, texts[0], "只请求未生效的 result 照旧带完整 errors 附言")
	assert.NotContains(t, texts[0], "已停止")
}

// 打断标记的抑制边界（票 39 决策 47）：仅当“已请求停止”标记在场且正文恰
// 为标记文本时不上传——标记不在场（真实用户恰好输入这串文本的回显）照旧
// 上传；其余消息（tool_result 摘要等）不受影响；uuid 照常登记进 known
// （监视器的自行判定不受影响）。
func TestInterruptMarker_SuppressedOnlyWhenStopRequested(t *testing.T) {
	// marker 构造打断标记的 user 事件（IsReplay 置位：user 回显在代理侧即时
	// 合帧上传，白盒直连才能在无轮边界的情况下看到上传结果）。
	marker := func(text string) claudeEvent {
		return claudeEvent{
			Type: "user", UUID: "marker-uuid", SessionID: "sid-m", IsReplay: true,
			Blocks: []claudeBlock{{Kind: "text", Text: text}},
		}
	}
	m, up := newTestManager(t, nil)

	// 标记不在场：照旧上传。
	sess := &managedSession{rowID: "row-m1", known: map[string]bool{}}
	m.handleEvent(sess, marker("[Request interrupted by user]"))
	assert.Len(t, uploadedUserTexts(up.snapshot(), "row-m1"), 1, "未请求停止时标记照旧上传")

	// 标记在场：不上传、证据落定，uuid 照常登记。
	sess = &managedSession{rowID: "row-m2", known: map[string]bool{}}
	m.mu.Lock()
	sess.stopRequested = true
	m.mu.Unlock()
	m.handleEvent(sess, marker("[Request interrupted by user]"))
	assert.Empty(t, uploadedUserTexts(up.snapshot(), "row-m2"), "停止标记在场的打断标记不上传")
	m.mu.Lock()
	_, ok := sess.known["marker-uuid"]
	seen := sess.stopMarkerSeen
	m.mu.Unlock()
	assert.True(t, ok, "uuid 照常登记（监视器的自行判定不受影响）")
	assert.True(t, seen, "纯打断标记应落证据标记（收尾 result 由此改写）")

	// 标记在场但正文不同（普通回显）：照旧上传。
	m.handleEvent(sess, marker("普通消息"))
	assert.Contains(t, uploadedUserTexts(up.snapshot(), "row-m2"), "普通消息", "标记只压制恰好的正文")

	// 标记在场 + 同一事件里还带失败的工具结果：只有标记文本被摘掉，失败
	// 结果仍按票 48 的固定文案上传（成功的工具结果已不再上传）。
	sess = &managedSession{rowID: "row-m3", known: map[string]bool{}}
	m.mu.Lock()
	sess.stopRequested = true
	m.mu.Unlock()
	m.handleEvent(sess, claudeEvent{
		Type: "user", UUID: "tr-uuid", SessionID: "sid-m", IsReplay: true,
		Blocks: []claudeBlock{
			{Kind: "text", Text: "[Request interrupted by user]"},
			{Kind: "tool_result", IsError: true, Text: "boom"},
		},
	})
	got := uploadedUserTexts(up.snapshot(), "row-m3")
	require.Len(t, got, 1, "只有标记文本被摘掉")
	assert.Equal(t, "工具出错：", got[0], "失败的工具结果只留固定文案（票 48）")

	// 工具打断变体（CLI 打断工具执行的形态，藏在 tool_result 摘要里，票 39
	// 实测：Exit code 137\n[Request interrupted by user for tool use]）：英文
	// 原文不出代理，改写为白话“工具结果：已停止”（role 不变，网页的工具步
	// 骤配对不受影响），同样落证据。
	sess = &managedSession{rowID: "row-m4", known: map[string]bool{}}
	m.mu.Lock()
	sess.stopRequested = true
	m.mu.Unlock()
	m.handleEvent(sess, claudeEvent{
		Type: "user", UUID: "tool-int-uuid", SessionID: "sid-m", IsReplay: true,
		Blocks: []claudeBlock{
			{Kind: "tool_result", Text: "Exit code 137\n[Request interrupted by user for tool use]"},
		},
	})
	got = uploadedUserTexts(up.snapshot(), "row-m4")
	require.Len(t, got, 1, "工具打断变体应改写而不是原样上传")
	assert.Equal(t, "工具结果：已停止", got[0], "工具打断变体改写为白话")
	m.mu.Lock()
	seen = sess.stopMarkerSeen
	m.mu.Unlock()
	require.True(t, seen, "工具打断变体应落证据标记")
	// 证据落定 → 紧随的收尾 result 改写成“已停止”形态。
	m.handleEvent(sess, claudeEvent{
		Type: "result", Subtype: "error_during_execution", SessionID: "sid-m",
		IsError: true, NumTurns: 1, DurationMS: 50,
		Errors: []string{"[ ede_diagnostic] result_type=user last_content_type=n/a stop_reason=null"},
	})
	turnEnds := turnEndLines(up.snapshot(), "row-m4")
	require.Len(t, turnEnds, 1, "应恰好一条轮次结束行，实际：%v", turnEnds)
	assert.Regexp(t, `^本轮结束（已停止，\d+ 轮，耗时 \d+\.\ds）$`, turnEnds[0],
		"证据在场的收尾 result 应改写成“已停止”白话形态")
}

// 工具打断变体在长输出后面也能识别（票 39）：toolResultSummary 截断到
// ~80 rune，摘要上的检测会把变体截丢——识别必须看 tool_result 的原始块文
// 本（票 39 实测形态：多行输出 + Exit code 137 + 变体标记）。
func TestInterruptMarker_ToolVariantDetectedOnRawText(t *testing.T) {
	long := strings.Repeat("部分输出，用于撑过摘要截断的长度限制。", 6) +
		"\nExit code 137\n[Request interrupted by user for tool use]"
	m, up := newTestManager(t, nil)
	sess := &managedSession{rowID: "row-m5", known: map[string]bool{}}
	m.mu.Lock()
	sess.stopRequested = true
	m.mu.Unlock()
	m.handleEvent(sess, claudeEvent{
		Type: "user", UUID: "long-tool-uuid", SessionID: "sid-m", IsReplay: true,
		Blocks: []claudeBlock{{Kind: "tool_result", Text: long}},
	})

	got := uploadedUserTexts(up.snapshot(), "row-m5")
	require.Len(t, got, 1, "工具打断变体应改写而不是原样上传")
	assert.Equal(t, "工具结果：已停止", got[0], "长输出后面的变体也应改写为白话")
	assert.NotContains(t, strings.Join(got, "\n"), "Request interrupted", "英文原文不得露出")
	m.mu.Lock()
	seen := sess.stopMarkerSeen
	m.mu.Unlock()
	assert.True(t, seen, "工具打断变体应落证据标记")
}

// 请求标记的生命周期（票 39 evidence 规则）：idle 会话的打断不置位（没有
// 可停止的轮，stop/interrupt 同口径）；running 轮的打断置位后不被提示写入
// 清除——清除只由“证据 + 收尾 result”或进程退出完成。
func TestStopMarker_NotSetWhenIdleAndSurvivesPromptWrite(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	startSession(t, m, folder, "row-hyg", "sid-1", "第一条")
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)

	// idle 会话的 interrupt（幂等路径）：无轮可停，标记不置位。
	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameSessionInterrupt, SessionRowID: "row-hyg"})
	m.mu.Lock()
	flag := m.sessions["row-hyg"].stopRequested
	m.mu.Unlock()
	assert.False(t, flag, "idle 会话的 interrupt 不应置位停止标记")

	// idle 会话的 stop：标记同样不置位——没有“已停止”行（首轮的正常
	// success 行不受影响），正常收尾 exited。
	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameSessionStop, SessionRowID: "row-hyg"})
	waitForState(t, up, agentserver.SessionStateExited, 10*time.Second)
	for _, text := range turnEndLines(up.snapshot(), "row-hyg") {
		assert.NotContains(t, text, "已停止", "idle 会话的 stop 不得产生“已停止”行")
	}
}

// spawning 窗口的打断同样走“已停止”证据链（票 39）：首条提示已写入、
// CLI 的 init 未到（state 仍是 spawning）时轮已经在途——打断同样置位请求
// 标记，打断痕迹被抑制、收尾 result 改写成“已停止”。
func TestSessionInterrupt_DuringSpawningYieldsStoppedLine(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_INTERRUPT_ABORT", "1")
	t.Setenv("FAKE_CLAUDE_INIT_DELAY_MS", "800") // init 迟到：打断落在 spawning 窗口
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	startSession(t, m, folder, "row-spawn", "sid-1", "慢轮消息")

	// 用例前置：首条提示已写入（打断必须晚于提示——先于提示的打断是“空
	// 闲期的杂散打断”，假 claude 正确地不带进新一轮）、init 未到，state
	// 仍是 spawning 而轮已在途。
	require.Eventually(t, func() bool {
		m.mu.Lock()
		sess := m.sessions["row-spawn"]
		m.mu.Unlock()
		return sess != nil && len(sentPromptTextsOf(t, m, sess)) > 0
	}, 5*time.Second, 5*time.Millisecond, "spawn 的首条提示应已写给 claude")
	m.mu.Lock()
	state := m.sessions["row-spawn"].state
	m.mu.Unlock()
	require.Equal(t, stateSpawning, state, "打断应落在 spawning 窗口（用例前置）")

	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameSessionInterrupt, SessionRowID: "row-spawn"})
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)

	assert.NotContains(t, uploadedUserTexts(up.snapshot(), "row-spawn"),
		"[Request interrupted by user]", "打断标记不上传（票 39）")
	turnEnds := turnEndLines(up.snapshot(), "row-spawn")
	require.Len(t, turnEnds, 1, "应恰好一条轮次结束行，实际：%v", turnEnds)
	assert.Regexp(t, `^本轮结束（已停止，\d+ 轮，耗时 \d+\.\ds）$`, turnEnds[0],
		"spawning 窗口的打断同样走“已停止”白话形态")
}

// 停止请求后、痕迹到达前写入的新提示不清除请求标记（票 39 evidence 规则）：
// steering 并入同一轮时，CLI 的打断标记照常被抑制、收尾 result 照常改写成
// “已停止”——提示写入不再参与标记的生命周期。
func TestSessionInterrupt_FlagSurvivesPromptWrite(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_INTERRUPT_ABORT", "1")
	t.Setenv("FAKE_CLAUDE_DELAY_MS", "1200")
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	startSession(t, m, folder, "row-1", "sid-1", "慢轮消息")
	waitForState(t, up, agentserver.SessionStateRunning, 10*time.Second)

	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameSessionInterrupt, SessionRowID: "row-1"})
	m.mu.Lock()
	flag := m.sessions["row-1"].stopRequested
	m.mu.Unlock()
	require.True(t, flag, "running 轮的 interrupt 应置位停止标记")

	// 痕迹/result 到达前写入新提示（steering 并入同一轮）：标记不得被清除。
	m.HandleCommand(agentserver.Frame{
		Type:            agentserver.FrameMessageSend,
		SessionRowID:    "row-1",
		ClaudeSessionID: "sid-1",
		Cwd:             folder,
		Text:            "打断后续聊",
	})
	m.mu.Lock()
	flagAfter := m.sessions["row-1"].stopRequested
	m.mu.Unlock()
	require.True(t, flagAfter, "提示写入不得清除停止标记（evidence 规则）")

	// 被打断的轮收尾：steering 回显照常上传，打断标记被抑制，轮次结束行是
	// “已停止”形态。
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)
	assert.Contains(t, uploadedUserTexts(up.snapshot(), "row-1"), "打断后续聊", "steering 回显照常上传")
	assert.NotContains(t, uploadedUserTexts(up.snapshot(), "row-1"), "[Request interrupted by user]", "打断标记不上传")
	turnEnds := turnEndLines(up.snapshot(), "row-1")
	require.Len(t, turnEnds, 1, "应恰好一条轮次结束行，实际：%v", turnEnds)
	assert.Regexp(t, `^本轮结束（已停止，\d+ 轮，耗时 \d+\.\ds）$`, turnEnds[0],
		"证据在场的收尾 result 应改写成“已停止”白话形态")
}
