// 代理拒绝可见化（票 27）的用例：错误帧按帧型变成用户可见结果——会话行
// 收敛 ended 并发布 agent.session_rejected；message.send 被拒发布
// agent.message_rejected（不落消息行、不改状态）；未知码归入 internal。
package agentserver_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/services/agentserver"
)

// setRowState 把播种行置为指定状态（用例在连接之前单协程操作）。
func setRowState(h *commandHarness, rowID, state string) {
	h.sessions.mu.Lock()
	defer h.sessions.mu.Unlock()
	row := h.sessions.rows[rowID]
	row.State = state
	h.sessions.rows[rowID] = row
}

func TestAgentError_MessageSendRejectedPublishesEvent(t *testing.T) {
	h := newCommandHarness(t)
	h.connect(t)

	h.conn.push(agentserver.Frame{
		Type:         agentserver.FrameError,
		Seq:          1,
		Error:        agentserver.AgentRejectAgentPaused,
		Received:     agentserver.FrameMessageSend,
		SessionRowID: "row-1",
	})
	require.Eventually(t, func() bool { return h.feed.count() == 1 }, time.Second, 5*time.Millisecond)
	ev := h.feed.last()
	assert.Equal(t, string(model.UserEventAgentMessageRejected), ev.Type)
	assert.Equal(t, "row-1", ev.RefID)
	assert.Equal(t, "row-1", ev.Payload["claude_session_id"])
	assert.Equal(t, agentserver.AgentRejectAgentPaused, ev.Payload["code"])
	assert.Empty(t, h.states.snapshot(), "message.send 被拒不落行、不改状态")
}

func TestAgentError_SessionStartRejectedEndsRowAndPublishes(t *testing.T) {
	h := newCommandHarness(t)
	setRowState(h, "row-1", model.ClaudeSessionStateRunning)
	h.connect(t)

	h.conn.push(agentserver.Frame{
		Type:         agentserver.FrameError,
		Seq:          1,
		Error:        agentserver.AgentRejectPairingRequired,
		Received:     agentserver.FrameSessionStart,
		SessionRowID: "row-1",
	})
	require.Eventually(t, func() bool { return h.feed.count() == 1 }, time.Second, 5*time.Millisecond)
	calls := h.states.snapshot()
	require.Len(t, calls, 1, "被拒的会话行应被收敛")
	assert.Equal(t, "row-1", calls[0].rowID)
	assert.Equal(t, model.ClaudeSessionStateEnded, calls[0].state)
	require.NotNil(t, calls[0].endedAt, "ended_at 必须记录")

	ev := h.feed.last()
	assert.Equal(t, string(model.UserEventAgentSessionRejected), ev.Type)
	assert.Equal(t, "row-1", ev.Payload["claude_session_id"])
	assert.Equal(t, agentserver.AgentRejectPairingRequired, ev.Payload["code"])
}

func TestAgentError_AlreadyEndedRowDoesNotRepeat(t *testing.T) {
	h := newCommandHarness(t)
	setRowState(h, "row-1", model.ClaudeSessionStateIdle)
	h.connect(t)

	h.conn.push(agentserver.Frame{
		Type:         agentserver.FrameError,
		Seq:          1,
		Error:        agentserver.AgentRejectSpawnFailed,
		Received:     agentserver.FrameSessionResume,
		SessionRowID: "row-1",
	})
	time.Sleep(100 * time.Millisecond)
	assert.Empty(t, h.states.snapshot(), "不再是 running 的行不重复收敛")
	assert.Equal(t, 0, h.feed.count(), "也不重复发事件")
}

func TestAgentError_UnknownCodeNormalizedToInternal(t *testing.T) {
	h := newCommandHarness(t)
	h.connect(t)

	h.conn.push(agentserver.Frame{
		Type:         agentserver.FrameError,
		Seq:          1,
		Error:        "send_failed",
		Received:     agentserver.FrameMessageSend,
		SessionRowID: "row-1",
	})
	require.Eventually(t, func() bool { return h.feed.count() == 1 }, time.Second, 5*time.Millisecond)
	assert.Equal(t, agentserver.AgentRejectInternal, h.feed.last().Payload["code"])
}

// —— 票 27 第 7 项：代理重启后的残留 running ——

// mapStates 是带行状态的内存写入假实现（可复用离线/重连对账）。
type mapStates struct {
	mu          sync.Mutex
	rows        map[string]string
	endedAt     map[string]bool
	endedTokens []string
}

func newMapStates(initial map[string]string) *mapStates {
	rows := make(map[string]string, len(initial))
	for id, state := range initial {
		rows[id] = state
	}
	return &mapStates{rows: rows, endedAt: map[string]bool{}}
}

func (m *mapStates) UpdateAgentSessionState(_ context.Context, _ string, rowID, _ string, state string, endedAt *time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows[rowID] = state
	m.endedAt[rowID] = endedAt != nil
	return nil
}

// UpdateAgentSessionStateFromViewOnly 票 65 审查：合并更新假实现。
func (m *mapStates) UpdateAgentSessionStateFromViewOnly(ctx context.Context, userID, rowID, sessionKey, state string, endedAt *time.Time, _ *string) error {
	return m.UpdateAgentSessionState(ctx, userID, rowID, sessionKey, state, endedAt)
}

// ClearViewOnly 票 65：去掉只读跟随标记（重连对账用例不涉及只读行）。
func (m *mapStates) ClearViewOnly(_ context.Context, _, _ string, _ *string) error {
	return nil
}

func (m *mapStates) EndActiveSessionsByToken(_ context.Context, tokenID string, _ time.Time) ([]model.ClaudeSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.endedTokens = append(m.endedTokens, tokenID)
	var ended []model.ClaudeSession
	for id, state := range m.rows {
		if state == model.ClaudeSessionStateRunning || state == model.ClaudeSessionStateWaiting {
			m.rows[id] = model.ClaudeSessionStateEnded
			m.endedAt[id] = true
			ended = append(ended, model.ClaudeSession{ID: id, UserID: agentToken.UserID, State: model.ClaudeSessionStateEnded})
		}
	}
	return ended, nil
}

func (m *mapStates) stateOf(rowID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rows[rowID]
}

func (m *mapStates) endedTokenIDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.endedTokens...)
}

// reconnectHarness 是同 Token 两条连接的宿主（重连登记场景）。
type reconnectHarness struct {
	svc      *agentserver.Service
	conn1    *fakeConn
	conn2    *fakeConn
	sessions *fakeSessions
	states   *mapStates
	feed     *fakeFeed
}

func newReconnectHarness(t *testing.T) *reconnectHarness {
	t.Helper()
	sessions := &fakeSessions{rows: map[string]model.ClaudeSession{}, purposes: map[string]string{}}
	for _, rowID := range []string{"row-live", "row-stale"} {
		sessions.rows[rowID] = model.ClaudeSession{
			ID: rowID, UserID: agentToken.UserID, APITokenID: agentToken.ID,
			SessionKey: "key-" + rowID, CWD: `C:/work/demo`,
			State: model.ClaudeSessionStateRunning,
		}
		sessions.purposes[agentToken.ID] = model.APITokenPurposeAgent
	}
	states := newMapStates(map[string]string{
		"row-live":  model.ClaudeSessionStateRunning,
		"row-stale": model.ClaudeSessionStateRunning,
	})
	tokens := &fakeTokens{byPlain: map[string]model.APIToken{"plain-ok": agentToken}}
	feed := &fakeFeed{}
	svc := agentserver.New(agentserver.Config{
		Clock:          clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Tokens:         tokens,
		Store:          &fakeStore{seqs: map[string]int64{}},
		Feed:           feed,
		Tx:             &fakeTx{},
		Sessions:       sessions,
		States:         states,
		AuthTimeout:    2 * time.Second,
		MaxUnauthPerIP: 2,
	})
	return &reconnectHarness{svc: svc, conn1: newFakeConn(), conn2: newFakeConn(), sessions: sessions, states: states, feed: feed}
}

// start 起一条连接并在测试结束保证处理器退出。
func (h *reconnectHarness) start(t *testing.T, conn *fakeConn) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.svc.HandleConnection(ctx, conn, func() {})
	}()
	t.Cleanup(func() {
		conn.peerClosed()
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("连接处理器没有退出")
		}
	})
	return cancel
}

// authAndAnnounce 完成认证与白名单上报（seq=1），等注册完成。
func (h *reconnectHarness) authAndAnnounce(t *testing.T, conn *fakeConn) {
	t.Helper()
	conn.push(agentserver.Frame{Type: agentserver.FrameAuth, Token: "plain-ok", Proto: 1})
	frames := conn.awaitFrames(t, 1)
	require.Equal(t, agentserver.FrameAuthOK, frames[0].Type, "第二条连接必须替换旧连接")
	require.Eventually(t, func() bool { return h.svc.Online(agentToken.ID) }, time.Second, 5*time.Millisecond)
	conn.push(agentserver.Frame{Type: agentserver.FrameWhitelistAnnounce, Seq: 1, Folders: []string{`C:/work/demo`}})
	require.Eventually(t, func() bool {
		_, ok := h.svc.Announced(agentToken.ID)
		return ok
	}, time.Second, 5*time.Millisecond)
}

// TestReconnect_StaleRunningSessionsReconciled 复现并钉住票 27 第 7 项：
// 代理进程被强杀后重连（新连接替换旧连接，旧连接的 remove 不触发下线
// 回调），旧会话不能继续显示“正在工作”——重连登记时对账把仍为 running
// 的行标 ended；随后代理只重报存活会话，活行被写回 running，残留行保持
// ended。断言：重连完成后不存在“没有被重报却仍为 running”的行。
func TestReconnect_StaleRunningSessionsReconciled(t *testing.T) {
	h := newReconnectHarness(t)

	h.start(t, h.conn1)
	h.authAndAnnounce(t, h.conn1)
	// 第一条连接期间两条会话都在工作。
	h.conn1.push(agentserver.Frame{Type: agentserver.FrameSessionState, Seq: 2,
		SessionRowID: "row-live", State: agentserver.SessionStateRunning})
	h.conn1.push(agentserver.Frame{Type: agentserver.FrameSessionState, Seq: 3,
		SessionRowID: "row-stale", State: agentserver.SessionStateRunning})
	require.Eventually(t, func() bool {
		return h.states.stateOf("row-live") == model.ClaudeSessionStateRunning &&
			h.states.stateOf("row-stale") == model.ClaudeSessionStateRunning
	}, time.Second, 5*time.Millisecond)

	// 代理重启：第二条连接替换第一条（旧连接不会再触发下线回调）。
	h.start(t, h.conn2)
	h.authAndAnnounce(t, h.conn2)
	require.Contains(t, h.states.endedTokenIDs(), agentToken.ID, "重连登记必须触发一次对账")
	require.Eventually(t, func() bool {
		return h.states.stateOf("row-live") == model.ClaudeSessionStateEnded &&
			h.states.stateOf("row-stale") == model.ClaudeSessionStateEnded
	}, time.Second, 5*time.Millisecond, "对账后旧 running 行先收敛 ended")

	// 重连后的代理只重报存活会话 row-live。
	h.conn2.push(agentserver.Frame{Type: agentserver.FrameSessionState, Seq: 2,
		SessionRowID: "row-live", State: agentserver.SessionStateRunning})
	require.Eventually(t, func() bool {
		return h.states.stateOf("row-live") == model.ClaudeSessionStateRunning
	}, time.Second, 5*time.Millisecond, "存活会话经重报恢复 running")

	assert.Equal(t, model.ClaudeSessionStateRunning, h.states.stateOf("row-live"))
	assert.Equal(t, model.ClaudeSessionStateEnded, h.states.stateOf("row-stale"),
		"没有被重报的行不得残留 running（旧会话不能继续显示“正在工作”）")
}

// TestAgentError_MessageSendActiveLocallyPublishesEvent 票 64 的回归钉：
// `session_active_locally` 配 `received=message.send`（自动续开前的活跃守
// 卫命中）→ 发布 agent.message_rejected。事件与错误码都是既有词汇，本用
// 例钉住这条组合不被后续改动漏掉。
func TestAgentError_MessageSendActiveLocallyPublishesEvent(t *testing.T) {
	h := newCommandHarness(t)
	h.connect(t)

	h.conn.push(agentserver.Frame{
		Type:         agentserver.FrameError,
		Seq:          1,
		Error:        agentserver.AgentRejectSessionActiveLocally,
		Received:     agentserver.FrameMessageSend,
		SessionRowID: "row-1",
	})
	require.Eventually(t, func() bool { return h.feed.count() == 1 }, time.Second, 5*time.Millisecond)
	ev := h.feed.last()
	assert.Equal(t, string(model.UserEventAgentMessageRejected), ev.Type)
	assert.Equal(t, "row-1", ev.RefID)
	assert.Equal(t, "row-1", ev.Payload["claude_session_id"])
	assert.Equal(t, agentserver.AgentRejectSessionActiveLocally, ev.Payload["code"])
	assert.Empty(t, h.states.snapshot(), "message.send 被拒不落行、不改状态")
}

// TestAgentError_ViewOnlySessionRejectedPublishesWithoutStateChange 票 65 审查：
// 跟随行建行就是 ended，代理回 session_active_locally（60 秒守卫拒绝接管）
// 时也要发布 agent.session_rejected，且不改行状态（仍只读、已结束）。
func TestAgentError_ViewOnlySessionRejectedPublishesWithoutStateChange(t *testing.T) {
	h := newCommandHarness(t)
	h.sessions.seed("row-view", "key-view", "C:/work/demo", agentToken.ID, model.APITokenPurposeAgent)
	h.sessions.mu.Lock()
	row := h.sessions.rows["row-view"]
	row.State = model.ClaudeSessionStateEnded
	row.ViewOnly = true
	h.sessions.rows["row-view"] = row
	h.sessions.mu.Unlock()
	h.connect(t)

	h.conn.push(agentserver.Frame{
		Type:         agentserver.FrameError,
		Seq:          1,
		Error:        agentserver.AgentRejectSessionActiveLocally,
		Received:     agentserver.FrameSessionResume,
		SessionRowID: "row-view",
	})
	require.Eventually(t, func() bool { return h.feed.count() == 1 }, time.Second, 5*time.Millisecond)
	ev := h.feed.last()
	assert.Equal(t, string(model.UserEventAgentSessionRejected), ev.Type)
	assert.Equal(t, "row-view", ev.RefID)
	assert.Equal(t, agentserver.AgentRejectSessionActiveLocally, ev.Payload["code"])
	assert.Empty(t, h.states.snapshot(), "只读行被拒不落状态更新")

	h.sessions.mu.Lock()
	after := h.sessions.rows["row-view"]
	h.sessions.mu.Unlock()
	assert.True(t, after.ViewOnly, "仍为只读")
	assert.Equal(t, model.ClaudeSessionStateEnded, after.State, "仍为已结束")
}
