// services/agentserver 的用例（票 01）：首帧认证、认证前丢帧、seq 幂等、
// 未知帧容错、注册表的 Online/Send/下线回调。全部用内存假的连接与仓储，
// 不碰网络与数据库（WS 端点的黑盒矩阵在 transports/http）。
package agentserver_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/services/agentserver"
)

// fakeConn 是内存里的代理连接：测试往 inbound 塞帧，服务端写的帧进 outbound。
type fakeConn struct {
	mu          sync.Mutex
	inbound     chan agentserver.Frame
	outbound    []agentserver.Frame
	closed      bool
	closeCode   int
	closeReason string
	closeNow    bool
	notify      chan struct{}
	peerOnce    sync.Once
	// readLimits 记录 SetReadLimit 的调用（票 43：只在认证后上调一次）。
	readLimits []int64
}

func newFakeConn() *fakeConn {
	return &fakeConn{
		inbound: make(chan agentserver.Frame, 16),
		notify:  make(chan struct{}, 64),
	}
}

func (c *fakeConn) ReadFrame(ctx context.Context) (agentserver.Frame, error) {
	select {
	case f, ok := <-c.inbound:
		if !ok {
			return agentserver.Frame{}, errors.New("connection closed by peer")
		}
		return f, nil
	case <-ctx.Done():
		return agentserver.Frame{}, ctx.Err()
	}
}

func (c *fakeConn) WriteFrame(_ context.Context, frame agentserver.Frame) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("connection closed")
	}
	c.outbound = append(c.outbound, frame)
	select {
	case c.notify <- struct{}{}:
	default:
	}
	return nil
}

func (c *fakeConn) Close(code int, reason string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.closeCode = code
	c.closeReason = reason
	select {
	case c.notify <- struct{}{}:
	default:
	}
	return nil
}

func (c *fakeConn) CloseNow() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closeNow = true
}

// SetReadLimit 记录读上限的调整（票 43 的可选能力）：认证通过后应恰好
// 上调一次到 AgentReadLimit。
func (c *fakeConn) SetReadLimit(n int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.readLimits = append(c.readLimits, n)
}

func (c *fakeConn) push(f agentserver.Frame) { c.inbound <- f }

// peerClosed 幂等地模拟对端关闭（重复调用安全）。
func (c *fakeConn) peerClosed() { c.peerOnce.Do(func() { close(c.inbound) }) }

func (c *fakeConn) snapshot() []agentserver.Frame {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]agentserver.Frame, len(c.outbound))
	copy(out, c.outbound)
	return out
}

func (c *fakeConn) closedWith() (bool, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed, c.closeCode
}

// awaitFrames 等到服务端至少写出 want 帧，返回快照。
func (c *fakeConn) awaitFrames(t *testing.T, want int) []agentserver.Frame {
	t.Helper()
	require.Eventually(t, func() bool {
		return len(c.snapshot()) >= want
	}, 2*time.Second, 5*time.Millisecond, "应在超时前收到至少 %d 帧", want)
	return c.snapshot()
}

// fakeTokens 按明文查表返回 Token 行或错误。
type fakeTokens struct {
	byPlain map[string]model.APIToken
	err     error
}

func (f *fakeTokens) VerifyAgentToken(_ context.Context, plain string) (model.APIToken, error) {
	if f.err != nil {
		return model.APIToken{}, f.err
	}
	tok, ok := f.byPlain[plain]
	if !ok {
		return model.APIToken{}, errors.New("unknown token")
	}
	return tok, nil
}

// appendCall 记录一次落库调用。
type appendCall struct {
	userID    string
	sessionID string
	messages  int
	// rows 是原样收到的消息行（票 33 的 origin 断言用）。
	rows []model.AgentMessage
}

// fakeStore 按会话连续分配 seq 的假仓储。
type fakeStore struct {
	mu      sync.Mutex
	seqs    map[string]int64
	calls   []appendCall
	hasMsgs map[string]bool // 按 (userID, claudeSessionID) 预置“已有消息”（票 20 判定用）
	// 票 64：presence 按 (userID, claudeSessionID) 预置“已有消息”（follow
	// 帧的 import_history 判定用）；dropUUIDs 模拟真仓储把带 uuid 的整帧
	// 全部去重掉的行为（返回空行集）。
	presence  map[string]bool
	dropUUIDs bool
}

func (f *fakeStore) AppendMessages(_ context.Context, userID, claudeSessionID string, msgs []model.AgentMessage) ([]model.AgentMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, appendCall{
		userID: userID, sessionID: claudeSessionID, messages: len(msgs),
		rows: append([]model.AgentMessage(nil), msgs...),
	})
	out := make([]model.AgentMessage, 0, len(msgs))
	for i := range msgs {
		if f.dropUUIDs && msgs[i].SourceUUID != "" {
			continue // 整帧都被去重：跳过的不占 seq（假实现直接不编号）
		}
		f.seqs[claudeSessionID]++
		row := msgs[i]
		row.Seq = f.seqs[claudeSessionID]
		out = append(out, row)
	}
	return out, nil
}

// MessagePresence 返回预置的“已有消息”集合（票 64：follow 帧的
// import_history 判定用假实现）。
func (f *fakeStore) MessagePresence(_ context.Context, userID string, sessionIDs []string) (map[string]bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]bool{}
	for _, sid := range sessionIDs {
		if f.presence[userID+"\x00"+sid] {
			out[sid] = true
		}
	}
	return out, nil
}

func (f *fakeStore) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// lastMessages 取最近一次 AppendMessages 收到的消息行（票 33 的 origin 断
// 言用）；没有调用记录返回 nil。
func (f *fakeStore) lastMessages() []model.AgentMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return nil
	}
	return f.calls[len(f.calls)-1].rows
}

// HasMessages 按 (userID, claudeSessionID) 查预置的“已有消息”表（票 20：
// import_history 判定的假实现；未预置按无消息处理）。
func (f *fakeStore) HasMessages(_ context.Context, userID, claudeSessionID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hasMsgs[userID+"\x00"+claudeSessionID], nil
}

// fakeFeed 记录事件写入。
type fakeFeed struct {
	mu     sync.Mutex
	events []model.UserEvent
}

func (f *fakeFeed) Append(_ context.Context, userID string, typ model.UserEventType, refID string, payload map[string]any) (model.UserEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, model.UserEvent{UserID: userID, Type: string(typ), RefID: refID, Payload: payload})
	return model.UserEvent{UserID: userID, Type: string(typ), RefID: refID, Payload: payload}, nil
}

func (f *fakeFeed) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.events)
}

func (f *fakeFeed) last() model.UserEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.events[len(f.events)-1]
}

// all 取已记录的全部事件快照（多条事件的顺序断言用）。
func (f *fakeFeed) all() []model.UserEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]model.UserEvent(nil), f.events...)
}

// fakeTx 直接执行：单协程用例不需要真事务。
type fakeTx struct{}

func (f *fakeTx) WithinTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

// harness 是本包用例的宿主。
type harness struct {
	svc    *agentserver.Service
	conn   *fakeConn
	tokens *fakeTokens
	store  *fakeStore
	feed   *fakeFeed
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	tokens := &fakeTokens{byPlain: map[string]model.APIToken{}}
	store := &fakeStore{seqs: map[string]int64{}}
	feed := &fakeFeed{}
	svc := agentserver.New(agentserver.Config{
		Clock:          clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Tokens:         tokens,
		Store:          store,
		Feed:           feed,
		Tx:             &fakeTx{},
		AuthTimeout:    2 * time.Second,
		MaxUnauthPerIP: 2,
	})
	return &harness{svc: svc, conn: newFakeConn(), tokens: tokens, store: store, feed: feed}
}

// agentToken 是一条合法的代理 Token 行。
var agentToken = model.APIToken{
	ID: "tok-1", UserID: "user-1", PublicID: "pub123456789",
	Purpose: model.APITokenPurposeAgent,
}

// run 在后台起一个连接的处理器，并在测试结束时保证它退出。
func (h *harness) run(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.svc.HandleConnection(ctx, h.conn, func() {})
	}()
	t.Cleanup(func() {
		h.conn.peerClosed() // 对端关闭
		cancel()            // 兜底取消，保证处理器退出
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("连接处理器没有退出")
		}
	})
}

// connect 完成认证并等注册表登记，返回宿主（已认证、已注册）。
func (h *harness) connect(t *testing.T) {
	t.Helper()
	h.tokens.byPlain["plain-ok"] = agentToken
	h.run(t)
	h.conn.push(agentserver.Frame{Type: agentserver.FrameAuth, Token: "plain-ok", Proto: 1})
	frames := h.conn.awaitFrames(t, 1)
	require.Equal(t, agentserver.FrameAuthOK, frames[0].Type)
	require.Equal(t, agentToken.PublicID, frames[0].AgentID)
	require.Eventually(t, func() bool {
		return h.svc.Online(agentToken.ID)
	}, time.Second, 5*time.Millisecond, "认证通过后应已注册")
}

func TestBeginUnauth_LimitsPerIPAndIdempotentRelease(t *testing.T) {
	h := newHarness(t)

	first := h.svc.BeginUnauth("1.2.3.4")
	require.NotNil(t, first)
	second := h.svc.BeginUnauth("1.2.3.4")
	require.NotNil(t, second)
	require.Nil(t, h.svc.BeginUnauth("1.2.3.4"), "超过上限应拒绝")
	require.NotNil(t, h.svc.BeginUnauth("5.6.7.8"), "别的 IP 不受影响")

	first()
	first() // 重复 release 不得把计数打穿
	require.NotNil(t, h.svc.BeginUnauth("1.2.3.4"), "重复 release 不能多退名额")
}

// 票 43：读上限按认证状态分档——认证前不动（32 KiB），认证通过后恰好上调
// 一次到 AgentReadLimit（4 MiB）。
func TestHandleConnection_RaisesReadLimitAfterAuth(t *testing.T) {
	h := newHarness(t)
	h.connect(t)

	h.conn.mu.Lock()
	limits := append([]int64(nil), h.conn.readLimits...)
	h.conn.mu.Unlock()
	require.Equal(t, []int64{agentserver.AgentReadLimit}, limits,
		"认证通过后应把读上限上调到 4 MiB（且只在认证后调一次）")
	assert.Equal(t, 32<<10, agentserver.AgentReadLimitPreAuth)
	assert.Equal(t, 4<<20, agentserver.AgentReadLimit)
}

func TestHandleConnection_AuthOKRegistersOnlineAndDeliversSend(t *testing.T) {
	h := newHarness(t)
	offline := make(chan string, 1)
	h.svc.Registry().SetOfflineHook(func(tokenID string) { offline <- tokenID })

	h.connect(t)

	// 下发通道：注册表的 Send 能把帧送到这条连接。
	require.True(t, h.svc.Send(agentToken.ID, agentserver.Frame{Type: agentserver.FramePing}))
	frames := h.conn.awaitFrames(t, 2)
	require.Equal(t, agentserver.FramePing, frames[len(frames)-1].Type)

	// 对端关闭 → 下线回调与 Online=false。
	h.conn.peerClosed()
	require.Eventually(t, func() bool {
		return !h.svc.Online(agentToken.ID)
	}, time.Second, 5*time.Millisecond)
	select {
	case got := <-offline:
		assert.Equal(t, agentToken.ID, got)
	case <-time.After(time.Second):
		t.Fatal("下线回调没有被触发")
	}
}

func TestHandleConnection_SendToOfflineTokenFails(t *testing.T) {
	h := newHarness(t)
	assert.False(t, h.svc.Send("ghost", agentserver.Frame{Type: agentserver.FramePing}))
}

func TestHandleConnection_AuthErrorThenClose1008(t *testing.T) {
	h := newHarness(t)
	h.tokens.err = errors.New("rejected")
	h.run(t)
	h.conn.push(agentserver.Frame{Type: agentserver.FrameAuth, Token: "plain-bad", Proto: 1})

	frames := h.conn.awaitFrames(t, 1)
	assert.Equal(t, agentserver.FrameAuthError, frames[0].Type)
	require.Eventually(t, func() bool {
		closed, code := h.conn.closedWith()
		return closed && code == agentserver.ClosePolicyViolation
	}, time.Second, 5*time.Millisecond, "校验失败应回 auth_error 后以 1008 断开")
	assert.False(t, h.svc.Online(agentToken.ID), "未认证的连接不进注册表")
}

func TestHandleConnection_AuthTimeoutCloses1008(t *testing.T) {
	h := newHarness(t)
	tokens := &fakeTokens{byPlain: map[string]model.APIToken{}}
	store := &fakeStore{seqs: map[string]int64{}}
	h.svc = agentserver.New(agentserver.Config{
		Clock:          clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Tokens:         tokens,
		Store:          store,
		Feed:           h.feed,
		Tx:             &fakeTx{},
		AuthTimeout:    50 * time.Millisecond,
		MaxUnauthPerIP: 2,
	})
	h.run(t)

	require.Eventually(t, func() bool {
		closed, code := h.conn.closedWith()
		return closed && code == agentserver.ClosePolicyViolation
	}, time.Second, 5*time.Millisecond, "超时未认证应以 1008 断开")
	assert.False(t, h.svc.Online(agentToken.ID))
}

func TestHandleConnection_DiscardsFramesBeforeAuth(t *testing.T) {
	h := newHarness(t)
	h.tokens.byPlain["plain-ok"] = agentToken
	h.run(t)

	// 认证前的帧一律丢弃：不处理、不回应。
	h.conn.push(agentserver.Frame{Type: agentserver.FramePing})
	h.conn.push(agentserver.Frame{Type: agentserver.FrameMessagesAppend, Seq: 1,
		ClaudeSessionID: "sess-a",
		Messages: []agentserver.IncomingMessage{{
			Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: "偷偷塞的",
		}}})
	h.conn.push(agentserver.Frame{Type: agentserver.FrameAuth, Token: "plain-ok", Proto: 1})

	frames := h.conn.awaitFrames(t, 1)
	require.Len(t, frames, 1, "认证前不应产生任何回应帧")
	assert.Equal(t, agentserver.FrameAuthOK, frames[0].Type)
	assert.Equal(t, 0, h.store.callCount(), "认证前塞的消息不得落库")
}

func TestHandleConnection_MessagesAppendSeqIdempotentAndEvent(t *testing.T) {
	h := newHarness(t)
	h.connect(t)

	appendFrame := func(seq int64, text string) agentserver.Frame {
		return agentserver.Frame{Type: agentserver.FrameMessagesAppend, Seq: seq,
			ClaudeSessionID: "sess-a",
			Messages: []agentserver.IncomingMessage{
				{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText, Text: text, Seq: 1},
			},
		}
	}

	h.conn.push(appendFrame(1, "第一条"))
	require.Eventually(t, func() bool { return h.store.callCount() == 1 }, time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool { return h.feed.count() == 1 }, time.Second, 5*time.Millisecond)

	// 重放同一 seq：幂等丢弃，不落第二行。
	h.conn.push(appendFrame(1, "第一条"))
	h.conn.push(appendFrame(3, "跳号")) // 乱序/缺口同样丢弃
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, 1, h.store.callCount(), "重放与跳号的帧不得落库")
	assert.Equal(t, 1, h.feed.count(), "丢弃的帧不发事件")

	// 接着发 seq=2：正常处理，事件载荷带会话与 max_seq。
	h.conn.push(appendFrame(2, "第二条"))
	require.Eventually(t, func() bool { return h.store.callCount() == 2 }, time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool { return h.feed.count() == 2 }, time.Second, 5*time.Millisecond)
	ev := h.feed.last()
	assert.Equal(t, model.UserEventAgentMessage, model.UserEventType(ev.Type))
	assert.Equal(t, "sess-a", ev.RefID)
	assert.Equal(t, "sess-a", ev.Payload["claude_session_id"])
	assert.Equal(t, int64(2), ev.Payload["max_seq"])
	assert.Equal(t, "user-1", ev.UserID, "事件发给属主")
}

func TestHandleConnection_InvalidAppendGetsErrorFrame(t *testing.T) {
	h := newHarness(t)
	h.connect(t)

	h.conn.push(agentserver.Frame{Type: agentserver.FrameMessagesAppend, Seq: 1,
		ClaudeSessionID: "sess-a",
		Messages: []agentserver.IncomingMessage{
			{Role: "robot", ContentType: model.AgentMessageContentTypeText, Text: "非法角色"},
		}})
	frames := h.conn.awaitFrames(t, 2)
	last := frames[len(frames)-1]
	assert.Equal(t, agentserver.FrameError, last.Type)
	assert.Equal(t, "invalid_frame", last.Error)
	assert.Equal(t, 0, h.store.callCount(), "校验失败的批次不得落库")
}

func TestHandleConnection_UnknownFrameKeepsConnection(t *testing.T) {
	h := newHarness(t)
	h.connect(t)

	h.conn.push(agentserver.Frame{Type: "wat"})
	frames := h.conn.awaitFrames(t, 2)
	last := frames[len(frames)-1]
	assert.Equal(t, agentserver.FrameError, last.Type)
	assert.Equal(t, "unknown_frame", last.Error)
	assert.Equal(t, "wat", last.Received)

	// 连接仍然可用：pong 静默处理（保活语义），之后注册表的 ping 也能到。
	h.conn.push(agentserver.Frame{Type: agentserver.FramePong})
	require.True(t, h.svc.Send(agentToken.ID, agentserver.Frame{Type: agentserver.FramePing}))
	require.Eventually(t, func() bool {
		for _, f := range h.conn.snapshot() {
			if f.Type == agentserver.FramePing {
				return true
			}
		}
		return false
	}, time.Second, 5*time.Millisecond)
	closed, _ := h.conn.closedWith()
	assert.False(t, closed, "未知帧与 pong 都不应断开连接")
}
