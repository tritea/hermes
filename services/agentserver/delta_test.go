// messages.delta 的服务器侧用例（票 07，TDD）：严格 seq 门、属主校验与
// messages.append 同口径（行不存在/不属属主一律 unknown_session，不给
// 探测通道）、只发总线不落库不发 user_events。帧类型用线上字面量（黑盒
// 视角，与服务端 Frame 的 JSON 形态对齐）。
package agentserver_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	"git.podcode.net/podcode/hermes/services/agentserver"
)

// deltaHarness 在指令通道宿主的基础上再挂事件总线（票 07 的发布依赖）。
type deltaHarness struct {
	*commandHarness
	bus *realtime.Bus
}

func newDeltaHarness(t *testing.T) *deltaHarness {
	t.Helper()
	sessions := &fakeSessions{rows: map[string]model.ClaudeSession{}, purposes: map[string]string{}}
	states := &fakeStates{}
	tokens := &fakeTokens{byPlain: map[string]model.APIToken{}}
	store := &fakeStore{seqs: map[string]int64{}}
	feed := &fakeFeed{}
	bus := realtime.NewBus()
	svc := agentserver.New(agentserver.Config{
		Clock:          clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Tokens:         tokens,
		Store:          store,
		Feed:           feed,
		Tx:             &fakeTx{},
		Sessions:       sessions,
		States:         states,
		Bus:            bus,
		AuthTimeout:    2 * time.Second,
		MaxUnauthPerIP: 2,
	})
	h := &deltaHarness{
		commandHarness: &commandHarness{
			harness:  &harness{svc: svc, conn: newFakeConn(), tokens: tokens, store: store, feed: feed},
			sessions: sessions,
			states:   states,
		},
		bus: bus,
	}
	h.sessions.seed("row-1", "sess-key-1", `C:/work/demo`, agentToken.ID, model.APITokenPurposeAgent)
	return h
}

// deltaOf 构造一条 messages.delta（线上字面量）。
func deltaOf(seq int64, rowID, streamID string, blockIndex int, text string) agentserver.Frame {
	return agentserver.Frame{Type: "messages.delta", Seq: seq,
		ClaudeSessionID: rowID, StreamID: streamID, BlockIndex: blockIndex, Text: text}
}

// messages.delta：校验通过后发布 agent.delta 总线事件（claude_session_id
// 与 agent.message 载荷同口径，都是会话行 ID）；不落库、不发 user_events
// （增量是易失的实时信号，终稿由 messages.append 权威落库）。
func TestHandleConnection_MessagesDeltaPublishesBusEvent(t *testing.T) {
	h := newDeltaHarness(t)
	h.connect(t)

	sub := h.bus.Subscribe(agentToken.UserID)
	defer sub.Close()

	h.conn.push(deltaOf(1, "row-1", "msg_1", 0, "你好"))
	select {
	case ev := <-sub.C:
		assert.Equal(t, realtime.EventAgentDelta, ev.Type)
		assert.Equal(t, "row-1", ev.RefID)
		require.NotNil(t, ev.Payload)
		assert.Equal(t, "row-1", ev.Payload["claude_session_id"], "与 agent.message 事件同口径（会话行 ID）")
		assert.Equal(t, "msg_1", ev.Payload["stream_id"])
		assert.Equal(t, 0, ev.Payload["block_index"])
		assert.Equal(t, "你好", ev.Payload["text"])
	case <-time.After(2 * time.Second):
		t.Fatal("messages.delta 必须发布 agent.delta 总线事件")
	}

	// 不落库、不发 user_events。
	time.Sleep(80 * time.Millisecond)
	assert.Equal(t, 0, h.store.callCount(), "增量不落库（终稿由 messages.append 权威落库）")
	assert.Equal(t, 0, h.feed.count(), "增量不发 user_events")

	// seq 门：重复与跳号丢弃；属主校验：别人的会话回 unknown_session；
	// 缺会话键/流 id：invalid_frame。
	h.conn.push(deltaOf(1, "row-1", "msg_1", 0, "重放"))
	h.conn.push(deltaOf(3, "row-1", "msg_1", 0, "跳号"))
	h.conn.push(deltaOf(2, "ghost-row", "msg_1", 0, "别人会话"))
	h.conn.push(deltaOf(2, "", "msg_1", 0, "缺会话"))
	time.Sleep(120 * time.Millisecond)
	// 第一条事件已在上面消费：通道里不得再有新事件（重复/跳号/越权不发布）。
	assert.Equal(t, 0, bufferedDeltaEvents(sub), "重复/跳号/越权的增量不得发布")

	var codes []string
	for _, f := range h.conn.snapshot() {
		if f.Type == agentserver.FrameError {
			codes = append(codes, f.Error)
		}
	}
	assert.Contains(t, codes, "unknown_session", "别人的会话回 unknown_session（不给探测通道）")
	assert.Contains(t, codes, "invalid_frame", "缺会话键回 invalid_frame")

	// 水位仍停在 1：合法的 seq=2 能接上（错误帧不推进水位）。
	h.conn.push(deltaOf(2, "row-1", "msg_1", 0, "第二条"))
	select {
	case ev := <-sub.C:
		assert.Equal(t, "第二条", ev.Payload["text"])
	case <-time.After(2 * time.Second):
		t.Fatal("错误帧不得推进水位：合法的 seq=2 必须被处理")
	}
}

// bufferedDeltaEvents 数订阅通道里积压的 agent.delta（非阻塞排干后计数，
// 仅测试断言用）。
func bufferedDeltaEvents(sub *realtime.Subscription) int {
	n := 0
	for {
		select {
		case ev := <-sub.C:
			if ev.Type == realtime.EventAgentDelta {
				n++
			}
		default:
			return n
		}
	}
}

// messages.delta 与 append 交错：增量帧推进水位后，append 的 seq 接得上
// （同一水位序列，两类帧共用一个门）。
func TestHandleConnection_MessagesDeltaAndAppendShareWatermark(t *testing.T) {
	h := newDeltaHarness(t)
	h.connect(t)
	sub := h.bus.Subscribe(agentToken.UserID)
	defer sub.Close()

	h.conn.push(deltaOf(1, "row-1", "msg_1", 0, "增量"))
	select {
	case <-sub.C:
	case <-time.After(2 * time.Second):
		t.Fatal("增量帧应被受理")
	}
	h.conn.push(appendOf(2, "终稿"))
	require.Eventually(t, func() bool { return h.store.callCount() == 1 }, time.Second, 10*time.Millisecond,
		"增量帧推进水位后，append(seq=2) 必须落库")
}
