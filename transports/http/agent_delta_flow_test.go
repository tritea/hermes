// 实时流式的黑盒 BDD（票 07）：假代理发 messages.delta → 长轮询（事件流
// 端点的透传旁路）收到 agent.delta 事件且不落库；终稿 messages.append
// 照常落库并发 agent.message 事件。
package http_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
)

// deltaFrameOf 构造 messages.delta（线上字面量，黑盒视角）。
func deltaFrameOf(seq int64, rowID, streamID string, blockIndex int, text string) agentFrame {
	return agentFrame{
		Type:            "messages.delta",
		Seq:             seq,
		ClaudeSessionID: rowID,
		StreamID:        streamID,
		BlockIndex:      blockIndex,
		Text:            text,
	}
}

func TestAgentWS_MessagesDeltaStreamsThroughEventsPoll(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, _, userID := newAgentUser(t, k, "delta-stream@example.com")
	rowID := uuid.NewString()
	seedAgentSession(t, k, userID, rowID, "claude-sess-delta")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)

	// 透传是“到达即交付”（≤300ms 硬约束，不做服务端攒批——合帧在代理侧）：
	// 每个增量由当时挂着的长轮询立即收走。逐条验证：挂轮询 → 发一帧增量
	// → 该轮询立即返回并携带这一帧。
	receiveDelta := func(seq int64, text string) {
		t.Helper()
		res := k.PollAsync("cursor=0&wait=25")
		time.Sleep(150 * time.Millisecond) // 让轮询真正挂进等待
		writeAgentFrame(t, ws, deltaFrameOf(seq, rowID, "msg_stream_1", 0, text))
		select {
		case r := <-res:
			require.Equal(t, http.StatusOK, r.Status)
			require.Len(t, r.Page.Events, 1, "到达即交付：一次挂起收一帧增量")
			ev := r.Page.Events[0]
			assert.Zero(t, ev.Seq, "agent.delta 不占事件 seq 序列")
			assert.Equal(t, "agent.delta", ev.Type)
			assert.Equal(t, rowID, ev.RefID)
			payload := ev.Payload
			assert.Equal(t, rowID, payload["claude_session_id"], "与 agent.message 事件同口径（会话行 ID）")
			assert.Equal(t, "msg_stream_1", payload["stream_id"])
			assert.Equal(t, float64(0), payload["block_index"])
			assert.Equal(t, text, payload["text"])
			assert.Equal(t, int64(0), r.Page.Cursor, "delta 不推进游标")
		case <-time.After(2 * time.Second):
			t.Fatalf("增量 %q 必须在等待窗口内透传给事件流", text)
		}
	}
	receiveDelta(1, "你")
	receiveDelta(2, "好")

	// 不落库：GET /sessions/{id}/messages 数量不变。
	page := sessionMessagesOf(t, k, access, rowID, "0", "50")
	assert.Empty(t, page.Messages, "增量不落库（终稿由 messages.append 权威落库）")

	// 属主校验：别人的会话回 unknown_session，不给探测通道。
	writeAgentFrame(t, ws, deltaFrameOf(3, uuid.NewString(), "m", 0, "x"))
	f, err := readAgentFrame(t, ws)
	require.NoError(t, err)
	assert.Equal(t, "error", f.Type)
	assert.Equal(t, "unknown_session", f.Error)
	_ = access

	// 终稿照常落库（增量推进水位后，append 的 seq 接得上）。
	writeAgentFrame(t, ws, appendFrameOf(3, rowID, "你好（终稿）"))
	require.Eventually(t, func() bool {
		page = sessionMessagesOf(t, k, access, rowID, "0", "50")
		return len(page.Messages) == 1
	}, 3*time.Second, 50*time.Millisecond)
	assert.Equal(t, "你好（终稿）", page.Messages[0].Text)
}
