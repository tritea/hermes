package ingest_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	hookeventrepo "git.podcode.net/podcode/hermes/repository/hookevent"
	sessionrepo "git.podcode.net/podcode/hermes/repository/session"
	servicesingest "git.podcode.net/podcode/hermes/services/ingest"
)

// followCall 记录一次 FollowTrigger 触发。
type followCall struct {
	ctx         context.Context
	userID      string
	hookTokenID string
	localRowID  string
	sessionKey  string
	cwd         string
}

// recordFollow 记录触发并断言次数的假 FollowTrigger。
type recordFollow struct {
	mu    sync.Mutex
	calls []followCall
}

func (r *recordFollow) OnHookSessionRegistered(ctx context.Context, userID, hookTokenID, localRowID, sessionKey, cwd string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, followCall{
		ctx: ctx, userID: userID, hookTokenID: hookTokenID,
		localRowID: localRowID, sessionKey: sessionKey, cwd: cwd,
	})
}

func (r *recordFollow) snapshot() []followCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]followCall(nil), r.calls...)
}

// awaitCalls 等待异步触发至少出现 want 次并返回快照。
func (r *recordFollow) awaitCalls(t *testing.T, want int) []followCall {
	t.Helper()
	require.Eventually(t, func() bool {
		return len(r.snapshot()) >= want
	}, 2*time.Second, 5*time.Millisecond, "应触发至少 %d 次", want)
	return r.snapshot()
}

// startWithFollow 构造带 FollowTrigger 的 ingest 服务（真实仓储）。
func startWithFollow(t *testing.T, trigger servicesingest.FollowTrigger) *harness {
	t.Helper()
	h := start(t)
	h.Svc = servicesingest.New(servicesingest.Config{
		Clock:         h.Clock,
		Sessions:      sessionrepo.NewStore(h.DB),
		Events:        hookeventrepo.NewStore(h.DB),
		FollowTrigger: trigger,
	})
	return h
}

type ctxMark struct{}

// TestIngestFollowTrigger_CoreEventsInvokeOnce 四个核心事件在会话登记成功
// 后各触发一次（异步），带属主、hooks 接入码、本机行 ID、会话键与 cwd，
// 且保留请求 ctx 的值（票 66 方案 E，契约 §1.5）。
func TestIngestFollowTrigger_CoreEventsInvokeOnce(t *testing.T) {
	rec := &recordFollow{}
	h := startWithFollow(t, rec)
	const cwd = "/home/x/demo"
	now := h.Clock.Now()

	// SessionEnd 的载荷没有 cwd：先播种一条带 cwd 的既有行，验证沿用行上的 cwd。
	require.NoError(t, h.DB.Create(&model.ClaudeSession{
		ID: newID(), UserID: h.Token.UserID, APITokenID: h.Token.ID,
		SessionKey: "core-session-end", CWD: cwd, State: model.ClaudeSessionStateIdle,
		FirstSeenAt: now, CreatedAt: now,
	}).Error)

	cases := []struct {
		name       string
		path       string
		body       string
		sessionKey string
	}{
		{"user-prompt-submit", "user-prompt-submit", `{"session_id":"core-submit","cwd":"/home/x/demo"}`, "core-submit"},
		{"permission-request", "permission-request", `{"session_id":"core-permission","cwd":"/home/x/demo","tool_name":"Bash","tool_input":{"command":"ls"}}`, "core-permission"},
		{"stop", "stop", `{"session_id":"core-stop","cwd":"/home/x/demo"}`, "core-stop"},
		{"session-end", "session-end", `{"session_id":"core-session-end","reason":"exit"}`, "core-session-end"},
	}

	for i, tc := range cases {
		ctx := context.WithValue(ctxIP(), ctxMark{}, tc.name)
		resp, eventRec, err := h.Svc.Ingest(ctx, h.report(tc.path, []byte(tc.body)))
		require.NoError(t, err, tc.name)
		encoded, err := model.EncodeHookResponse(resp)
		require.NoError(t, err)
		assert.Equal(t, "{}", string(encoded), tc.name)
		require.Equal(t, model.HookOutcomePassed, eventRec.Outcome, tc.name)
		require.NotEmpty(t, eventRec.ClaudeSessionID, tc.name)

		calls := rec.awaitCalls(t, i+1)
		require.Len(t, calls, i+1, "%s 应恰好触发一次", tc.name)
		call := calls[i]
		assert.Equal(t, h.Token.UserID, call.userID, tc.name)
		assert.Equal(t, h.Token.ID, call.hookTokenID, tc.name)
		assert.Equal(t, eventRec.ClaudeSessionID, call.localRowID, tc.name)
		assert.Equal(t, tc.sessionKey, call.sessionKey, tc.name)
		assert.Equal(t, cwd, call.cwd, tc.name)
		assert.Equal(t, tc.name, call.ctx.Value(ctxMark{}), "%s 应保留请求 ctx 的值", tc.name)
	}
	assert.Len(t, rec.snapshot(), 4)
}

// TestIngestFollowTrigger_NoTriggerWhenSessionNotRegistered registerSession
// 失败（sess 为 nil）时不触发，响应照常是空对象。
func TestIngestFollowTrigger_NoTriggerWhenSessionNotRegistered(t *testing.T) {
	h := start(t)
	rec := &recordFollow{}
	svc := servicesingest.New(servicesingest.Config{
		Clock:         h.Clock,
		Sessions:      failingSessions{},
		Events:        hookeventrepo.NewStore(h.DB),
		FollowTrigger: rec,
	})
	resp, eventRec, err := svc.Ingest(ctxIP(), h.report("user-prompt-submit",
		[]byte(`{"session_id":"s1","cwd":"/home/x/demo"}`)))
	require.NoError(t, err)
	encoded, err := model.EncodeHookResponse(resp)
	require.NoError(t, err)
	assert.Equal(t, "{}", string(encoded))
	assert.Empty(t, eventRec.ClaudeSessionID)
	assert.Empty(t, rec.snapshot(), "登记失败不触发跟随")
}

// TestIngestFollowTrigger_SkipsNoCwdAndReminderEvents SessionEnd 首见（行上
// 没有 cwd）不触发；两个附加提醒事件（Notification、StopFailure）不触发。
func TestIngestFollowTrigger_SkipsNoCwdAndReminderEvents(t *testing.T) {
	rec := &recordFollow{}
	h := startWithFollow(t, rec)

	_, eventRec, err := h.Svc.Ingest(ctxIP(), h.report("session-end",
		[]byte(`{"session_id":"first-seen","reason":"exit"}`)))
	require.NoError(t, err)
	assert.Equal(t, model.HookOutcomePassed, eventRec.Outcome)
	assert.Empty(t, rec.snapshot(), "SessionEnd 首见无 cwd 不触发")

	_, eventRec, err = h.Svc.Ingest(ctxIP(), h.report("notification",
		[]byte(`{"session_id":"n1","cwd":"/home/x/demo","notification_type":"permission_prompt"}`)))
	require.NoError(t, err)
	assert.Equal(t, model.HookOutcomePassed, eventRec.Outcome)

	_, eventRec, err = h.Svc.Ingest(ctxIP(), h.report("stop-failure",
		[]byte(`{"session_id":"sf1","cwd":"/home/x/demo","error":"API error"}`)))
	require.NoError(t, err)
	assert.Equal(t, model.HookOutcomePassed, eventRec.Outcome)

	time.Sleep(50 * time.Millisecond)
	assert.Empty(t, rec.snapshot(), "提醒事件不触发自动跟随")
}

// blockingFollow 是阻塞到 release 才返回的 FollowTrigger（模拟慢数据库）。
type blockingFollow struct {
	started chan context.Context
	release chan struct{}
	done    chan struct{}
	once    sync.Once
}

func newBlockingFollow() *blockingFollow {
	return &blockingFollow{
		started: make(chan context.Context, 1),
		release: make(chan struct{}),
		done:    make(chan struct{}),
	}
}

func (b *blockingFollow) releaseNow() {
	b.once.Do(func() { close(b.release) })
}

func (b *blockingFollow) OnHookSessionRegistered(ctx context.Context, _, _, _, _, _ string) {
	b.started <- ctx
	<-b.release
	close(b.done)
}

// TestIngestFollowTrigger_DoesNotBlockResponseAndDetachesCancel 跟随触发在
// 独立协程里异步执行：Hook 事件的回应不因触发方缓慢而变慢；触发 ctx 脱离
// 请求取消信号，并带独立的短超时。
func TestIngestFollowTrigger_DoesNotBlockResponseAndDetachesCancel(t *testing.T) {
	blocker := newBlockingFollow()
	t.Cleanup(blocker.releaseNow)
	h := startWithFollow(t, blocker)
	reqCtx, cancel := context.WithCancel(ctxIP())

	type result struct {
		resp model.HookResponse
		rec  model.HookEvent
		err  error
	}
	done := make(chan result, 1)
	go func() {
		resp, rec, err := h.Svc.Ingest(reqCtx, h.report("user-prompt-submit",
			[]byte(`{"session_id":"async-1","cwd":"/home/x/demo"}`)))
		done <- result{resp: resp, rec: rec, err: err}
	}()

	var res result
	select {
	case res = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Hook 回应不应等待缓慢的跟随触发")
	}
	require.NoError(t, res.err)
	encoded, err := model.EncodeHookResponse(res.resp)
	require.NoError(t, err)
	assert.Equal(t, "{}", string(encoded))
	assert.Equal(t, model.HookOutcomePassed, res.rec.Outcome)
	cancel() // 请求结束后取消请求 ctx：触发 ctx 不应被带走

	var triggerCtx context.Context
	select {
	case triggerCtx = <-blocker.started:
	case <-time.After(2 * time.Second):
		t.Fatal("跟随触发应在独立协程里启动")
	}
	select {
	case <-blocker.done:
		t.Fatal("触发方仍在阻塞")
	default:
	}
	assert.NoError(t, triggerCtx.Err(), "触发 ctx 不应随请求取消")
	deadline, ok := triggerCtx.Deadline()
	require.True(t, ok, "触发 ctx 应带独立的短超时")
	assert.Greater(t, time.Until(deadline), time.Duration(0))
	assert.LessOrEqual(t, time.Until(deadline), 6*time.Second, "短超时约 5 秒")

	blocker.releaseNow()
	select {
	case <-blocker.done:
	case <-time.After(2 * time.Second):
		t.Fatal("解除阻塞后触发方应结束")
	}
}

// TestIngestFollowTrigger_NilAndPanicDoNotAffectResponse 接缝为 nil、typed
// nil 或实现方恐慌都不影响上报回应（失败即退回）。
func TestIngestFollowTrigger_NilAndPanicDoNotAffectResponse(t *testing.T) {
	t.Run("typed nil 适配器", func(t *testing.T) {
		var nilTrigger servicesingest.FollowTriggerFunc
		h := startWithFollow(t, nilTrigger)
		resp, eventRec, err := h.Svc.Ingest(ctxIP(), h.report("user-prompt-submit",
			[]byte(`{"session_id":"s1","cwd":"/home/x/demo"}`)))
		require.NoError(t, err)
		encoded, err := model.EncodeHookResponse(resp)
		require.NoError(t, err)
		assert.Equal(t, "{}", string(encoded))
		assert.Equal(t, model.HookOutcomePassed, eventRec.Outcome)
	})
	t.Run("实现方恐慌", func(t *testing.T) {
		panicked := make(chan struct{})
		panicking := servicesingest.FollowTriggerFunc(func(context.Context, string, string, string, string, string) {
			close(panicked)
			panic("trigger boom")
		})
		h := startWithFollow(t, panicking)
		resp, eventRec, err := h.Svc.Ingest(ctxIP(), h.report("user-prompt-submit",
			[]byte(`{"session_id":"s1","cwd":"/home/x/demo"}`)))
		require.NoError(t, err)
		encoded, err := model.EncodeHookResponse(resp)
		require.NoError(t, err)
		assert.Equal(t, "{}", string(encoded))
		assert.Equal(t, model.HookOutcomePassed, eventRec.Outcome)
		assert.NotEmpty(t, eventRec.ClaudeSessionID, "会话照常登记")
		select {
		case <-panicked:
		case <-time.After(2 * time.Second):
			t.Fatal("跟随触发应在独立协程里运行")
		}
		time.Sleep(20 * time.Millisecond) // 让协程里的 recover 落完
	})
}
