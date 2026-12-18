// 实时流式的代理侧用例（票 07，TDD）：stream_event 行解析只取 text_delta、
// “当前流 id”随 message_start 维护并在 result 清空、增量按 (stream_id,
// block_index) 合帧（~200ms 或事件边界）、轮边界清空累积状态。事件形态
// 对照 research/cli-capabilities.md 第 2 节的实测 JSON。
package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// baseClaudeArgs 必须带 --include-partial-messages：没有它 stdout 不出现
// stream_event 行，实时流式退化为“等终稿”（票 07）。
func TestBaseClaudeArgs_IncludePartialMessages(t *testing.T) {
	assert.Contains(t, baseClaudeArgs(), "--include-partial-messages")
}

// parse+fold：stream_event 只折出 text_delta 增量；流 id 取最近一次
// message_start 的消息 id；thinking_delta / input_json_delta 与其余流事件
// 一律不上传（thinking 是内部推理、工具参数增量无意义——终稿由
// messages.append 权威落库）。
func TestStreamFold_ForwardsTextDeltaOnly(t *testing.T) {
	f := &streamFolder{}
	out := func(line string) (claudeEvent, bool) { return f.fold(parseClaudeLine([]byte(line))) }

	// message_start：只更新“当前流 id”，不上传。
	_, emit := out(`{"type":"stream_event","session_id":"s-1","event":{"type":"message_start","message":{"id":"msg_1"}}}`)
	assert.False(t, emit)

	// text_delta：折成 stream_delta，带当前流 id 与块序号。
	ev, emit := out(`{"type":"stream_event","session_id":"s-1","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"你"}}}`)
	require.True(t, emit)
	assert.Equal(t, eventStreamDelta, ev.Type)
	assert.Equal(t, "msg_1", ev.StreamID)
	assert.Equal(t, 0, ev.BlockIndex)
	assert.Equal(t, "你", ev.DeltaText)

	// thinking_delta / input_json_delta：不上传。
	_, emit = out(`{"type":"stream_event","session_id":"s-1","event":{"type":"content_block_delta","index":1,"delta":{"type":"thinking_delta","thinking":"……"}}}`)
	assert.False(t, emit, "thinking 是内部推理，不上传")
	_, emit = out(`{"type":"stream_event","session_id":"s-1","event":{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"a\""}}}`)
	assert.False(t, emit, "工具参数增量无意义，不上传")

	// 其余流事件（content_block_stop / message_delta / message_stop）不上传。
	_, emit = out(`{"type":"stream_event","session_id":"s-1","event":{"type":"content_block_stop","index":0}}`)
	assert.False(t, emit)
	_, emit = out(`{"type":"stream_event","session_id":"s-1","event":{"type":"message_stop"}}`)
	assert.False(t, emit)

	// 非流事件原样放行。
	ev, emit = out(`{"type":"assistant","session_id":"s-1","message":{"content":[{"type":"text","text":"终稿"}]}}`)
	require.True(t, emit)
	assert.Equal(t, "assistant", ev.Type)
}

// 流 id 状态：message_start 缺失时增量的流 id 是空串；result 清空状态
// （旧轮的流 id 不带进新轮）。
func TestStreamFold_TracksCurrentMessageID(t *testing.T) {
	f := &streamFolder{}
	// 没有 message_start 就出现的 delta（协议上不应发生）：流 id 空串。
	ev, emit := f.fold(parseClaudeLine([]byte(`{"type":"stream_event","session_id":"s-1","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"x"}}}`)))
	require.True(t, emit)
	assert.Empty(t, ev.StreamID)

	// message_start 更新当前流 id。
	f.fold(parseClaudeLine([]byte(`{"type":"stream_event","session_id":"s-1","event":{"type":"message_start","message":{"id":"msg_9"}}}`)))
	ev, emit = f.fold(parseClaudeLine([]byte(`{"type":"stream_event","session_id":"s-1","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"y"}}}`)))
	require.True(t, emit)
	assert.Equal(t, "msg_9", ev.StreamID)

	// result 清空“当前流 id”。
	f.fold(parseClaudeLine([]byte(`{"type":"result","subtype":"success","session_id":"s-1","result":"done"}`)))
	ev, emit = f.fold(parseClaudeLine([]byte(`{"type":"stream_event","session_id":"s-1","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"z"}}}`)))
	require.True(t, emit)
	assert.Empty(t, ev.StreamID, "轮边界后不得沿用上一轮的流 id")
}

// deltasOf 取上游帧里的 messages.delta。
func deltasOf(up *fakeUpstream) []agentserver.Frame {
	var out []agentserver.Frame
	for _, f := range up.snapshot() {
		if f.Type == agentserver.FrameMessagesDelta {
			out = append(out, f)
		}
	}
	return out
}

// 合帧（事件边界）：同一 (stream_id, block_index) 的增量合成一个
// messages.delta 帧；不同键各一帧；轮边界 result 清空累积状态（新轮增量
// 另起新帧）。claude_session_id 是会话行 ID（与 messages.append 同语义）。
func TestSessionManager_DeltaMergingAtEventBoundary(t *testing.T) {
	m, up := newTestManager(t, nil)
	sess := &managedSession{rowID: "row-1", claudeSID: "sid-1"}

	m.handleEvent(sess, claudeEvent{Type: eventStreamDelta, StreamID: "msg_1", BlockIndex: 0, DeltaText: "你好"})
	m.handleEvent(sess, claudeEvent{Type: eventStreamDelta, StreamID: "msg_1", BlockIndex: 0, DeltaText: "，世"})
	// 未到边界：还没有帧。
	assert.Empty(t, deltasOf(up), "未到合帧边界不得发帧")

	// 不同 (stream_id, block_index) 不合并。
	m.handleEvent(sess, claudeEvent{Type: eventStreamDelta, StreamID: "msg_1", BlockIndex: 1, DeltaText: "块1"})

	// 事件边界（assistant 终稿）：先冲掉累积增量，再上传终稿。
	m.handleEvent(sess, claudeEvent{Type: "assistant"})
	deltas := deltasOf(up)
	require.Len(t, deltas, 2, "两个 (stream_id, block_index) 各一帧")
	// 同一次冲刷里不同键的帧序按 map 遍历（无顺序契约），按键断言内容。
	byBlock := map[int]agentserver.Frame{}
	for _, d := range deltas {
		byBlock[d.BlockIndex] = d
	}
	assert.Equal(t, "你好，世", byBlock[0].Text)
	assert.Equal(t, "msg_1", byBlock[0].StreamID)
	assert.Equal(t, "row-1", byBlock[0].ClaudeSessionID, "claude_session_id 是会话行 ID（票 01 契约）")
	assert.Equal(t, "块1", byBlock[1].Text)

	// 轮边界 result 清空累积状态：result 后新轮的增量另起新帧，不粘旧内容。
	m.handleEvent(sess, claudeEvent{Type: "result"})
	m.handleEvent(sess, claudeEvent{Type: eventStreamDelta, StreamID: "msg_2", BlockIndex: 0, DeltaText: "新轮"})
	m.handleEvent(sess, claudeEvent{Type: "assistant"})
	deltas = deltasOf(up)
	require.Len(t, deltas, 3)
	assert.Equal(t, "新轮", deltas[2].Text, "result 之后不得沿用上一轮的累积")
	assert.Equal(t, "msg_2", deltas[2].StreamID)
	assert.Equal(t, 0, deltas[2].BlockIndex)
}

// 定时冲刷路径：flushDeltas 取走累积段并合成一个 messages.delta 帧。
// （runSession 的 ticker 接线由 TestSessionStart_DeltaFlushByTimerWindow
// 用真实子进程驱动。）
func TestSessionManager_DeltaFlushByTimer(t *testing.T) {
	m, up := newTestManager(t, nil)
	sess := &managedSession{rowID: "row-1", claudeSID: "sid-1"}

	m.handleEvent(sess, claudeEvent{Type: eventStreamDelta, StreamID: "msg_1", BlockIndex: 0, DeltaText: "定时"})
	m.handleEvent(sess, claudeEvent{Type: eventStreamDelta, StreamID: "msg_1", BlockIndex: 0, DeltaText: "冲刷"})
	assert.Empty(t, deltasOf(up), "冲刷前不得发帧")

	m.flushDeltas(sess)
	deltas := deltasOf(up)
	require.Len(t, deltas, 1, "同键增量合成一帧")
	assert.Equal(t, "定时冲刷", deltas[0].Text)
	assert.Equal(t, "msg_1", deltas[0].StreamID)
	assert.Equal(t, 0, deltas[0].BlockIndex)
	assert.Equal(t, "row-1", deltas[0].ClaudeSessionID)

	// 再冲刷：无累积时是空操作（不产生空帧）。
	m.flushDeltas(sess)
	assert.Len(t, deltasOf(up), 1)
}

// 合帧窗口（全链路）：增量段跨越窗口间隔到达时，由 runSession 的合帧
// ticker 冲刷——不等事件边界也能逐字送达（本地链路延迟上限 ≈ 窗口）。
// 用 50ms 窗口与 250ms 段间隔拉开确定性的时序余量。
func TestSessionStart_DeltaFlushByTimerWindow(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_STREAM_TEXT", "流式,增量,片段")
	t.Setenv("FAKE_CLAUDE_STREAM_STEP_MS", "250")
	m, up := newTestManager(t, func(c *SessionConfig) { c.DeltaFlush = 50 * time.Millisecond })
	startSession(t, m, startOf(m), "row-1", "sid-1", "第一条消息")

	// 等到轮边界：三段增量被窗口冲成至少两帧（第一段先于第二段到达就被
	// 50ms 窗口冲走），拼接仍是完整文本（不丢片段、按序累积）。
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateIdle {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "会话应走到轮边界")

	deltas := deltasOf(up)
	require.GreaterOrEqual(t, len(deltas), 2, "窗口冲刷应把间隔到达的增量拆成多帧")
	merged := ""
	for _, d := range deltas {
		assert.Equal(t, "row-1", d.ClaudeSessionID)
		merged += d.Text
	}
	assert.Equal(t, "流式", deltas[0].Text, "第一段在窗口到点时被单独冲出")
	assert.Equal(t, "流式增量片段", merged, "跨帧拼接不丢片段、按序累积")
}

// 全链路（假 claude 的 stream_event 模式）：增量按合帧窗口发出、终稿照常
// 落在 messages.append，claude_session_id 口径一致。
func TestSessionStart_StreamsPartialDeltas(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_STREAM_TEXT", "流式,增量,片段")
	m, up := newTestManager(t, nil)
	startSession(t, m, startOf(m), "row-1", "sid-1", "第一条消息")

	// 等到轮边界（idle）：增量帧与终稿都已发出。
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateIdle {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "会话应走到轮边界")

	deltas := deltasOf(up)
	require.NotEmpty(t, deltas, "应发出 messages.delta 增量帧")
	merged := ""
	for _, d := range deltas {
		assert.Equal(t, "row-1", d.ClaudeSessionID, "增量帧挂会话行 ID")
		assert.NotEmpty(t, d.StreamID, "增量帧带流 id（message_start 的消息 id）")
		assert.Equal(t, 0, d.BlockIndex)
		merged += d.Text
	}
	assert.Equal(t, "流式增量片段", merged, "同键增量按序合并，不丢片段")

	// 终稿由 messages.append 权威上传。
	var finalText string
	for _, f := range up.snapshot() {
		if f.Type != agentserver.FrameMessagesAppend {
			continue
		}
		for _, msg := range f.Messages {
			if msg.Role == "assistant" {
				finalText = msg.Text
			}
		}
	}
	assert.Equal(t, "PONG", finalText, "终稿由 messages.append 权威上传")
}
