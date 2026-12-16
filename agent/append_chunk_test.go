// messages.append 的分帧用例（票 43，spec 决策 50）：代理不再发无界帧——
// 单帧序列化后 ≤ maxAppendFrameBytes（256 KiB），单条超预算的消息独占一
// 帧，顺序不变、同一 ClaudeSessionID。历史回填、每轮合帧与监视上传都走
// 同一个出口 sendAppend。
package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// appendFramesOf 取快照里某行的 messages.append 帧。
func appendFramesOf(frames []agentserver.Frame, rowID string) []agentserver.Frame {
	var out []agentserver.Frame
	for _, f := range frames {
		if f.Type == agentserver.FrameMessagesAppend && f.ClaudeSessionID == rowID {
			out = append(out, f)
		}
	}
	return out
}

// frameWireSize 按线上 JSON 形态计量一帧（测试断言“每帧 ≤ 预算”的口径）。
func frameWireSize(t *testing.T, f agentserver.Frame) int {
	t.Helper()
	raw, err := json.Marshal(f)
	require.NoError(t, err)
	return len(raw)
}

// appendTestMessage 构造一条约 (size×3) 字节的上传消息（“长”是 3 字节）。
func appendTestMessage(i, size int) agentserver.IncomingMessage {
	return agentserver.IncomingMessage{
		Role: "assistant", ContentType: "text",
		Text: fmt.Sprintf("%02d-%s", i, strings.Repeat("长", size)),
	}
}

// TestSendAppend_ChunksByByteBudget ④：多条大消息 → 多帧、每帧 ≤ 预算、
// 顺序不变、同一行 ID；单条超预算独占一帧；小批量仍是一帧。
func TestSendAppend_ChunksByByteBudget(t *testing.T) {
	m, up := newTestManager(t, nil)
	// 每条约 120KB：一帧预算 256KB，四条必然拆成多帧。
	m.sendAppend("row-chunk", []agentserver.IncomingMessage{
		appendTestMessage(1, 40_000), appendTestMessage(2, 40_000),
		appendTestMessage(3, 40_000), appendTestMessage(4, 40_000),
	})
	frames := appendFramesOf(up.snapshot(), "row-chunk")
	require.Greater(t, len(frames), 1, "多条大消息应拆成多帧")
	var order []string
	for _, f := range frames {
		assert.LessOrEqual(t, frameWireSize(t, f), maxAppendFrameBytes, "每帧都应 ≤ 预算")
		assert.Equal(t, "row-chunk", f.ClaudeSessionID, "每帧同一行 ID")
		for _, msg := range f.Messages {
			order = append(order, msg.Text[:2])
		}
	}
	assert.Equal(t, []string{"01", "02", "03", "04"}, order, "帧内与帧间顺序不变")
}

// 单条超预算的消息独占一帧（不与别的消息拼）。
func TestSendAppend_OversizedSingleMessageGetsOwnFrame(t *testing.T) {
	m, up := newTestManager(t, nil)
	m.sendAppend("row-huge", []agentserver.IncomingMessage{
		appendTestMessage(1, 100_000), // ≈300KB，超过 256KB 预算
		appendTestMessage(2, 1),
	})
	frames := appendFramesOf(up.snapshot(), "row-huge")
	require.Len(t, frames, 2, "超预算消息独占一帧，后面的消息另起一帧")
	require.Len(t, frames[0].Messages, 1, "第一帧只有超预算的那条")
	assert.Equal(t, "01", frames[0].Messages[0].Text[:2])
	assert.Equal(t, "02", frames[1].Messages[0].Text[:2], "顺序不变")
}

// 小批量不拆：仍是一帧（不因分帧逻辑改变既有行为）。
func TestSendAppend_SmallBatchSingleFrame(t *testing.T) {
	m, up := newTestManager(t, nil)
	m.sendAppend("row-small", []agentserver.IncomingMessage{
		{Role: "user", ContentType: "text", Text: "小"},
		{Role: "assistant", ContentType: "text", Text: "也小"},
	})
	assert.Len(t, appendFramesOf(up.snapshot(), "row-small"), 1, "小批量仍是一帧")
}
