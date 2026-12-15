// 服务端主动结束会话的可见化（票 35）的用例：代理连接下线把该 Token 名下
// 未结束的行标 ended（票 02 写库语义不变）后，每条被结束的行都要发布一条
// agent.session_ended——feed（权威落库，长轮询按游标读取）与进程内总线
// （唤醒等待中的长轮询）同一机制；无活动行不发任何事件。载荷与
// agent.session_rejected 同形（ref_id=行 ID、claude_session_id=行 ID）但
// 不带 code——不是拒绝语义。实测补遗（票 35）：代理上报的 exited/error 把
// running/waiting 行收敛 ended 是同症状的另一条路径（claude 崩溃后没有
// result 消息跟随），同样要发布，只有 running/waiting→ended 才发。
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
// 落库）与 bus（长轮询唤醒），断言面覆盖两条通道。会话行假仓储一并装上
// （exited 路径的 prior 迁移门读行状态）。
type endedHarness struct {
	*harness
	states   *fakeStates
	sessions *fakeSessions
	subs     *realtime.Subscription
}

func newEndedHarness(t *testing.T, activeRows []model.ClaudeSession) *endedHarness {
	t.Helper()
	states := &fakeStates{activeByToken: map[string][]model.ClaudeSession{}}
	if len(activeRows) > 0 {
		states.activeByToken[agentToken.ID] = activeRows
	}
	sessions := &fakeSessions{rows: map[string]model.ClaudeSession{}, purposes: map[string]string{}}
	sessions.seed("row-1", "sess-key-1", `C:/work/demo`, agentToken.ID, model.APITokenPurposeAgent)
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
		Sessions:       sessions,
		States:         states,
		Bus:            bus,
		AuthTimeout:    2 * time.Second,
		MaxUnauthPerIP: 2,
	})
	h := &endedHarness{
		harness:  &harness{svc: svc, conn: newFakeConn(), tokens: tokens, store: store, feed: feed},
		states:   states,
		sessions: sessions,
		subs:     bus.Subscribe(agentToken.UserID),
	}
	t.Cleanup(func() { h.subs.Close() })
	return h
}

// markRowState 把播种行置为指定状态（exited 路径的 prior 取自这里；重复
// 上报的用例也要用它镜像真仓储的行状态推进）。
func (h *endedHarness) markRowState(rowID, state string) {
	h.sessions.mu.Lock()
	defer h.sessions.mu.Unlock()
	row := h.sessions.rows[rowID]
	row.State = state
	h.sessions.rows[rowID] = row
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

// —— 实测补遗（票 35，E2E 发现的 exited 路径）：先杀 claude 子进程、代
// 理还活着的一拍里代理上报 exited → 行标 ended，随后代理被杀时 onOffline
// 已无活动行、一条事件都没发——这条路径同样没有后续轮次信号（claude 崩
// 溃/被杀后没有 result 消息跟随），页面无从收敛。 ---

// TestAgentStateExitedPublishesSessionEnded：代理上报 exited（prior=running）
// 把行收敛 ended 后要发布一条 agent.session_ended——与 onOffline 同款事件
// 同形同机制（ref_id=行 ID、载荷不带 code）。
func TestAgentStateExitedPublishesSessionEnded(t *testing.T) {
	h := newEndedHarness(t, nil)
	h.markRowState("row-1", model.ClaudeSessionStateRunning)
	h.connect(t)

	h.conn.push(agentserver.Frame{Type: agentserver.FrameSessionState, Seq: 1,
		SessionRowID: "row-1", State: agentserver.SessionStateExited})
	require.Eventually(t, func() bool { return h.feed.count() == 1 }, time.Second, 5*time.Millisecond)

	ev := h.feed.last()
	assert.Equal(t, string(model.UserEventAgentSessionEnded), ev.Type)
	assert.Equal(t, "row-1", ev.RefID, "ref_id 是会话行 ID（与拒绝事件同形）")
	assert.Equal(t, agentToken.UserID, ev.UserID, "事件发给属主")
	assert.Equal(t, "row-1", ev.Payload["claude_session_id"])
	_, hasCode := ev.Payload["code"]
	assert.False(t, hasCode, "不是拒绝语义：载荷不带 code")
	require.Len(t, h.states.snapshot(), 1, "行状态照旧落行（票 02 语义不动）")
	assert.Equal(t, model.ClaudeSessionStateEnded, h.states.snapshot()[0].state)
	require.NotNil(t, h.states.snapshot()[0].endedAt, "exited 要记结束时间点")
}

// TestAgentStateExitedWithoutRunningPriorPublishesNothing：迁移门只在
// running/waiting→ended 才发——prior=idle 的 exited 上报与重复的 exited
// （行已是 ended）都不发，避免对不在跑的行刷“已结束”。
func TestAgentStateExitedWithoutRunningPriorPublishesNothing(t *testing.T) {
	h := newEndedHarness(t, nil)
	h.connect(t)

	// prior=idle：会话本就空闲，exited 上报不改变页面认知。
	h.markRowState("row-1", model.ClaudeSessionStateIdle)
	h.conn.push(agentserver.Frame{Type: agentserver.FrameSessionState, Seq: 1,
		SessionRowID: "row-1", State: agentserver.SessionStateExited})
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, 0, h.feed.count(), "idle→ended 不发事件")

	// 重复 exited：行已收敛（镜像真仓储的行状态推进），幂等重报不重复发。
	h.markRowState("row-1", model.ClaudeSessionStateEnded)
	h.conn.push(agentserver.Frame{Type: agentserver.FrameSessionState, Seq: 2,
		SessionRowID: "row-1", State: agentserver.SessionStateExited})
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, 0, h.feed.count(), "重复 exited 不重复发事件")
}
