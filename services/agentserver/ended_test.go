// 服务端主动结束会话的可见化（票 35）的用例：代理连接下线把该 Token 名下
// 未结束的行标 ended（票 02 写库语义不变）后，每条被结束的行都要发布一条
// agent.session_ended——feed（权威落库，长轮询按游标读取）与进程内总线
// （唤醒等待中的长轮询）同一机制；无活动行不发任何事件。载荷与
// agent.session_rejected 同形（ref_id=行 ID、claude_session_id=行 ID）但
// 不带 code——不是拒绝语义。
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

// endedHarness 是基础宿主加总线订阅：离线结束事件要同时到 feed（权威
// 落库）与 bus（长轮询唤醒），断言面覆盖两条通道。
type endedHarness struct {
	*harness
	states *fakeStates
	subs   *realtime.Subscription
}

func newEndedHarness(t *testing.T, activeRows []model.ClaudeSession) *endedHarness {
	t.Helper()
	states := &fakeStates{activeByToken: map[string][]model.ClaudeSession{}}
	if len(activeRows) > 0 {
		states.activeByToken[agentToken.ID] = activeRows
	}
	tokens := &fakeTokens{byPlain: map[string]model.APIToken{"plain-ok": agentToken}}
	store := &fakeStore{seqs: map[string]int64{}}
	feed := &fakeFeed{}
	bus := realtime.NewBus()
	svc := agentserver.New(agentserver.Config{
		Clock:          clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Tokens:         tokens,
		Store:          store,
		Feed:           feed,
		Tx:             &fakeTx{},
		States:         states,
		Bus:            bus,
		AuthTimeout:    2 * time.Second,
		MaxUnauthPerIP: 2,
	})
	h := &endedHarness{
		harness: &harness{svc: svc, conn: newFakeConn(), tokens: tokens, store: store, feed: feed},
		states:  states,
		subs:    bus.Subscribe(agentToken.UserID),
	}
	t.Cleanup(func() { h.subs.Close() })
	return h
}

// awaitBusEvents 等总线送满 want 条事件（超时即失败）。
func (h *endedHarness) awaitBusEvents(t *testing.T, want int) []realtime.Event {
	t.Helper()
	got := make([]realtime.Event, 0, want)
	for len(got) < want {
		select {
		case ev := <-h.subs.C:
			got = append(got, ev)
		case <-time.After(2 * time.Second):
			t.Fatalf("总线事件不足：要 %d 条，实收 %d 条", want, len(got))
		}
	}
	return got
}

// TestOffline_PublishesSessionEndedPerRow 钉住票 35 的主路径：代理断线后
// 该 Token 名下两行未结束会话被标 ended，且每行各发布一条
// agent.session_ended——ref_id 与载荷的 claude_session_id 都是行 ID（与
// agent.session_rejected 同形）、发给属主、不带 code（不是拒绝语义）；
// 总线唤醒与 feed 同形同序（长轮询据此立即重查）。
func TestOffline_PublishesSessionEndedPerRow(t *testing.T) {
	h := newEndedHarness(t, []model.ClaudeSession{
		{ID: "row-1", UserID: agentToken.UserID, State: model.ClaudeSessionStateRunning},
		{ID: "row-2", UserID: agentToken.UserID, State: model.ClaudeSessionStateWaiting},
	})
	h.connect(t)

	h.conn.peerClosed() // 代理断线 → onOffline 结束两行并逐行发布

	busEvents := h.awaitBusEvents(t, 2)
	require.Eventually(t, func() bool { return h.feed.count() == 2 }, time.Second, 5*time.Millisecond)

	feedEvents := h.feed.all()
	require.Len(t, feedEvents, 2)
	for i, rowID := range []string{"row-1", "row-2"} {
		ev := feedEvents[i]
		assert.Equal(t, string(model.UserEventAgentSessionEnded), ev.Type)
		assert.Equal(t, rowID, ev.RefID, "ref_id 是会话行 ID（与拒绝事件同形）")
		assert.Equal(t, agentToken.UserID, ev.UserID, "事件发给属主")
		assert.Equal(t, rowID, ev.Payload["claude_session_id"])
		_, hasCode := ev.Payload["code"]
		assert.False(t, hasCode, "不是拒绝语义：载荷不带 code")

		busEv := busEvents[i]
		assert.Equal(t, string(model.UserEventAgentSessionEnded), busEv.Type)
		assert.Equal(t, rowID, busEv.RefID, "总线唤醒与 feed 同形")
	}
}

// TestOffline_NoActiveRowsPublishesNothing：Token 名下没有未结束的行时，
// 下线只清登记、不动事件流——feed 与总线都安静（无事件可发就不发）。
func TestOffline_NoActiveRowsPublishesNothing(t *testing.T) {
	h := newEndedHarness(t, nil)
	h.connect(t)

	h.conn.peerClosed()
	time.Sleep(100 * time.Millisecond)

	assert.Equal(t, 0, h.feed.count(), "无活动行不发任何事件")
	select {
	case ev := <-h.subs.C:
		t.Fatalf("总线不该收到事件：%+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
}
