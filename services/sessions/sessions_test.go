package sessions_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/services"
	servicessessions "git.podcode.net/podcode/hermes/services/sessions"
)

// fakeStore 是会话视图的记录型仓储：返回预置视图并记录过滤参数。
type fakeStore struct {
	views    []model.ClaudeSessionView
	total    int64
	state    string
	page     int
	limit    int
	detail   *model.ClaudeSessionView
	events   []model.HookEvent
	eventsN  int64
	queued   int64
	notFound bool
	// 票 65：本机行的跟随行 ID 与查询次数（详情字段补全用例）。
	followRowID string
	followCalls int
	// 票 67：同会话键的 hooks 行清单与挂起提醒（interject 块用例）；错误注入
	// 与调用计数（降级与跳过查询的用例）。
	hookRows      []model.ClaudeSession
	hold          *model.Notice
	hookRowsErr   error
	holdErr       error
	hookRowsCalls int
	holdCalls     int
	// 票 68：对话读取模型的查询数据（ConversationOf 与列表用例用）。
	webRowOfLocal  *model.ClaudeSession
	webRows        []model.ClaudeSession
	webRowsByToken map[string][]model.ClaudeSession
	linkedRows     []model.ClaudeSession
	unlinkedRows   []model.ClaudeSession
	subAgentRows   []model.ClaudeSession
	hookMainRows   []model.ClaudeSession
	followRows     []model.ClaudeSession
	lastWindow     *time.Time
	lastWindowErr  error
	publicIDs      map[string]string
	// 票 68：查询错误注入（降级用例）。
	webRowErr    error
	hookRowsErr2 error
	// 票 71 重验：按接入码 ID 模拟已撤销/过期（该接入码的行不出现在
	// ListHookRowsBySessionKey 的结果里）。
	revokedTokens map[string]bool
}

// FollowRowIDOfLocal 是详情读取本机行跟随行 ID 的记录型假实现（票 65）。
func (f *fakeStore) FollowRowIDOfLocal(_ context.Context, _, _ string) (string, error) {
	f.followCalls++
	return f.followRowID, nil
}

// ListHookRowsBySessionKey 返回预置的 hooks 行清单（票 67 的 interject 解析
// 假实现；清单已按“最新在前”预置）。票 71 重验：过滤 revokedTokens 里
// 已撤销/过期的接入码的行，与真仓储的 JOIN 条件同语义。
func (f *fakeStore) ListHookRowsBySessionKey(_ context.Context, _, _ string) ([]model.ClaudeSession, error) {
	f.hookRowsCalls++
	if f.hookRowsErr != nil {
		return nil, f.hookRowsErr
	}
	if f.hookRowsErr2 != nil {
		return nil, f.hookRowsErr2
	}
	if len(f.revokedTokens) == 0 {
		return f.hookRows, nil
	}
	kept := make([]model.ClaudeSession, 0, len(f.hookRows))
	for i := range f.hookRows {
		if f.revokedTokens[f.hookRows[i].APITokenID] {
			continue
		}
		kept = append(kept, f.hookRows[i])
	}
	return kept, nil
}

// GetWebRowOfLocal 票 68：返回预置的网页行，没有回 ErrNotFound。
func (f *fakeStore) GetWebRowOfLocal(_ context.Context, _, _ string) (*model.ClaudeSession, error) {
	if f.webRowErr != nil {
		return nil, f.webRowErr
	}
	if f.webRowOfLocal == nil {
		return nil, model.ErrNotFound
	}
	out := *f.webRowOfLocal
	return &out, nil
}

// ListWebRowsByToken 票 68：返回预置的网页行（旧用例只设 webRowOfLocal
// 时退回它，兼容单条网页行夹具）。
func (f *fakeStore) ListWebRowsByToken(_ context.Context, _, tokenID string) ([]model.ClaudeSession, error) {
	if rows, ok := f.webRowsByToken[tokenID]; ok {
		return rows, nil
	}
	if f.webRows != nil {
		return f.webRows, nil
	}
	if f.webRowOfLocal != nil {
		return []model.ClaudeSession{*f.webRowOfLocal}, nil
	}
	return nil, nil
}

// ListHookRowsLinkedToToken 票 68：返回预置的已链接本机行。
func (f *fakeStore) ListHookRowsLinkedToToken(_ context.Context, _, _ string) ([]model.ClaudeSession, error) {
	return f.linkedRows, nil
}

// ListUnlinkedHookRows 票 68：返回预置的无链接本机行。
func (f *fakeStore) ListUnlinkedHookRows(_ context.Context, _ string) ([]model.ClaudeSession, error) {
	return f.unlinkedRows, nil
}

// ListHookSubAgentRows 票 68：返回预置的子代理行。
func (f *fakeStore) ListHookSubAgentRows(_ context.Context, _ string) ([]model.ClaudeSession, error) {
	return f.subAgentRows, nil
}

// ListHookMainRows 票 68 审查第 4 条：返回预置的 hooks 主行（缺省回退到
// linkedRows/unlinkedRows 与 hookRows 的合集，方便既有用例）。
func (f *fakeStore) ListHookMainRows(_ context.Context, _ string) ([]model.ClaudeSession, error) {
	if f.hookMainRows != nil {
		return f.hookMainRows, nil
	}
	all := make([]model.ClaudeSession, 0, len(f.linkedRows)+len(f.unlinkedRows)+len(f.hookRows))
	all = append(all, f.linkedRows...)
	all = append(all, f.unlinkedRows...)
	all = append(all, f.hookRows...)
	return all, nil
}

// ListFollowRowsByUser 票 68 审查第 4 条：返回预置的指向网页行（旧用例只
// 设 webRowOfLocal 且它带 follows_session_id 时退回它）。
func (f *fakeStore) ListFollowRowsByUser(_ context.Context, _ string) ([]model.ClaudeSession, error) {
	if f.followRows != nil {
		return f.followRows, nil
	}
	if f.webRowOfLocal != nil && f.webRowOfLocal.FollowsSessionID != "" {
		return []model.ClaudeSession{*f.webRowOfLocal}, nil
	}
	return nil, nil
}

// GetActiveHoldBySession 返回预置的挂起提醒（票 67；没有回 ErrNotFound）。
func (f *fakeStore) GetActiveHoldBySession(_ context.Context, _, _ string) (*model.Notice, error) {
	f.holdCalls++
	if f.holdErr != nil {
		return nil, f.holdErr
	}
	if f.hold == nil {
		return nil, model.ErrNotFound
	}
	return f.hold, nil
}

// LastLocalWindowAt 票 68：返回预置的最近本机窗口消息时刻。
func (f *fakeStore) LastLocalWindowAt(_ context.Context, _, _ string) (*time.Time, error) {
	if f.lastWindowErr != nil {
		return nil, f.lastWindowErr
	}
	return f.lastWindow, nil
}

// PublicIDOf 票 68：按 token ID 返回预置的 public_id。
func (f *fakeStore) PublicIDOf(_ context.Context, _, tokenID string) (string, error) {
	if pid, ok := f.publicIDs[tokenID]; ok {
		return pid, nil
	}
	return "", model.ErrNotFound
}

func (f *fakeStore) ListClaudeSessionViewsByUser(_ context.Context, _ string, state string, page, limit int) ([]model.ClaudeSessionView, int64, error) {
	f.state, f.page, f.limit = state, page, limit
	return f.views, f.total, nil
}

func (f *fakeStore) GetClaudeSessionViewByID(_ context.Context, _, _ string) (*model.ClaudeSessionView, error) {
	if f.notFound {
		return nil, model.ErrNotFound
	}
	return f.detail, nil
}

func (f *fakeStore) CountQueuedBySession(_ context.Context, _, _ string, _ time.Time) (int64, error) {
	return f.queued, nil
}

func (f *fakeStore) ListBySession(_ context.Context, _, _ string, page, limit int) ([]model.HookEvent, int64, error) {
	f.page, f.limit = page, limit
	return f.events, f.eventsN, nil
}

func newSvc(store *fakeStore) *servicessessions.Service {
	return servicessessions.New(servicessessions.Config{
		Clock:        clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Sessions:     store,
		Instructions: store,
		Events:       store,
	})
}

// TestList_ValidatesStateAndDefaults state 过滤取封闭词汇，分页缺省收敛。
func TestList_ValidatesStateAndDefaults(t *testing.T) {
	store := &fakeStore{views: []model.ClaudeSessionView{{TokenName: "机"}}, total: 1}
	svc := newSvc(store)

	// 非法 state：400 validation_failed。
	_, _, err := svc.List(context.Background(), "u", servicessessions.ListInput{State: "bogus"})
	require.Error(t, err)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 400, e.Status)

	// 合法：state 透传，缺省页收敛 1/20。
	views, total, err := svc.List(context.Background(), "u", servicessessions.ListInput{State: model.ClaudeSessionStateWaiting})
	require.NoError(t, err)
	assert.Equal(t, model.ClaudeSessionStateWaiting, store.state)
	assert.Equal(t, 1, store.page)
	assert.Equal(t, 20, store.limit)
	assert.Equal(t, int64(1), total)
	require.Len(t, views, 1)
	assert.Equal(t, "机", views[0].TokenName)

	// 超界 limit 收敛 20。
	_, _, err = svc.List(context.Background(), "u", servicessessions.ListInput{Limit: 500})
	require.NoError(t, err)
	assert.Equal(t, 20, store.limit)
}

// TestGet_QueuedCountAndNotFound 详情带排队指令数；未知会话 404。
func TestGet_QueuedCountAndNotFound(t *testing.T) {
	store := &fakeStore{detail: &model.ClaudeSessionView{TokenName: "机"}, queued: 3}
	svc := newSvc(store)

	view, queued, err := svc.Get(context.Background(), "u", "sess-1")
	require.NoError(t, err)
	assert.Equal(t, "机", view.TokenName)
	assert.Equal(t, int64(3), queued)

	// 未知会话：404，不泄露存在。
	store.notFound = true
	_, _, err = svc.Get(context.Background(), "u", "missing")
	e := assertNotFound(t, err)
	assert.Equal(t, 404, e.Status)
}

// TestEvents_RequiresOwnedSession 时间线先校验会话归属，未知会话 404。
func TestEvents_RequiresOwnedSession(t *testing.T) {
	store := &fakeStore{events: []model.HookEvent{{ID: "ev-1", Event: "Stop", Outcome: "passed"}}, eventsN: 1}
	svc := newSvc(store)

	items, total, err := svc.Events(context.Background(), "u", "sess-1", servicessessions.EventsInput{})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, items, 1)
	assert.Equal(t, "Stop", items[0].Event)
	assert.Equal(t, 1, store.page, "分页参数收敛")

	// 未知会话：404，不泄露存在。
	store.notFound = true
	_, _, err = svc.Events(context.Background(), "u", "missing", servicessessions.EventsInput{})
	e := assertNotFound(t, err)
	assert.Equal(t, 404, e.Status)
}

// assertNotFound 断言错误是 404 的业务错误。
func assertNotFound(t *testing.T, err error) *services.Error {
	t.Helper()
	require.Error(t, err)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	return e
}

// TestGet_FillsFollowSessionIDForHookRows 票 65：本机（hook 用途）行的详情
// 填其跟随行 ID；代理行不填也不查；没有跟随行时保持空串。
func TestGet_FillsFollowSessionIDForHookRows(t *testing.T) {
	hookView := &model.ClaudeSessionView{
		ClaudeSession: model.ClaudeSession{ID: "local-1", State: model.ClaudeSessionStateRunning},
		TokenPurpose:  model.APITokenPurposeHooks,
	}
	store := &fakeStore{detail: hookView, followRowID: "row-follow-1"}
	svc := newSvc(store)

	view, _, err := svc.Get(context.Background(), "u", "local-1")
	require.NoError(t, err)
	assert.Equal(t, "row-follow-1", view.FollowSessionID, "本机行填跟随行 ID")
	assert.Equal(t, 1, store.followCalls)

	// 没有跟随行：空串。
	store.followRowID = ""
	view, _, err = svc.Get(context.Background(), "u", "local-1")
	require.NoError(t, err)
	assert.Empty(t, view.FollowSessionID)

	// 代理行不查也不填。
	agentStore := &fakeStore{
		detail: &model.ClaudeSessionView{
			ClaudeSession: model.ClaudeSession{ID: "row-agent", State: model.ClaudeSessionStateRunning},
			TokenPurpose:  model.APITokenPurposeAgent,
		},
		followRowID: "should-not-appear",
	}
	agentSvc := newSvc(agentStore)
	view, _, err = agentSvc.Get(context.Background(), "u", "row-agent")
	require.NoError(t, err)
	assert.Empty(t, view.FollowSessionID)
	assert.Zero(t, agentStore.followCalls, "非本机行不查跟随行")
}

// untilAt 构造相对假时钟的时刻指针。
func untilAt(d time.Duration) *time.Time {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(d)
	return &at
}

// hookView 构造一条本机行视图（hooks 用途）。
func hookView(id, key string, followup *time.Time) *model.ClaudeSessionView {
	return &model.ClaudeSessionView{
		ClaudeSession: model.ClaudeSession{
			ID: id, SessionKey: key, State: model.ClaudeSessionStateRunning, FollowupUntil: followup,
		},
		TokenPurpose: model.APITokenPurposeHooks,
	}
}

// followView 构造一条只读跟随行视图（agent 用途、view_only=true）。
func followView(id, key string) *model.ClaudeSessionView {
	return &model.ClaudeSessionView{
		ClaudeSession: model.ClaudeSession{
			ID: id, SessionKey: key, State: model.ClaudeSessionStateEnded, ViewOnly: true,
		},
		TokenPurpose: model.APITokenPurposeAgent,
	}
}

// TestGet_Interject_HookRow 本机行页面：enabled=true、本机行就是自身、
// 状态随读视图；挂起字段只在未到期时给（hold_notice_id 来自挂起提醒），
// 已到期或没有挂起窗口时连挂起提醒都不查。
func TestGet_Interject_HookRow(t *testing.T) {
	future := untilAt(5 * time.Minute)
	store := &fakeStore{
		detail: hookView("local-1", "key-1", future),
		hold:   &model.Notice{ID: "notice-hold-1"},
	}
	svc := servicessessions.New(servicessessions.Config{
		Clock:    clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Sessions: store, Instructions: store, Events: store, Holds: store,
	})

	view, _, err := svc.Get(context.Background(), "u", "local-1")
	require.NoError(t, err)
	require.NotNil(t, view.Interject)
	assert.True(t, view.Interject.Enabled)
	assert.Equal(t, "local-1", *localIDOf(view.Interject))
	assert.Equal(t, model.ClaudeSessionStateRunning, *stateOf(view.Interject))
	require.NotNil(t, view.Interject.HoldUntil)
	assert.True(t, view.Interject.HoldUntil.Equal(*future))
	assert.Equal(t, "notice-hold-1", view.Interject.HoldNoticeID)
	assert.Equal(t, 1, store.holdCalls, "未到期的挂起窗口才查挂起提醒")

	// 已到期的挂起窗口：hold_until 为空，且不再查挂起提醒（否则每次详情都多
	// 一次无谓的查询）。
	past := untilAt(-time.Minute)
	store.detail = hookView("local-1", "key-1", past)
	view, _, err = svc.Get(context.Background(), "u", "local-1")
	require.NoError(t, err)
	require.NotNil(t, view.Interject)
	assert.Nil(t, view.Interject.HoldUntil, "已到期的窗口不给 hold_until")
	assert.Empty(t, view.Interject.HoldNoticeID, "没有未到期的挂起不查挂起提醒")
	assert.Equal(t, 1, store.holdCalls, "已到期时跳过查询")
}

// TestGet_Interject_SkipsHoldQueryWithoutActiveHold 没有挂起窗口（followup_until
// 为空）时连挂起提醒都不查（票 67 审查：详情是高频接口，能省就省）。
func TestGet_Interject_SkipsHoldQueryWithoutActiveHold(t *testing.T) {
	store := &fakeStore{
		detail: hookView("local-1", "key-1", nil),
		hold:   &model.Notice{ID: "notice-hold-1"},
	}
	svc := servicessessions.New(servicessessions.Config{
		Clock:    clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Sessions: store, Instructions: store, Events: store, Holds: store,
	})

	view, _, err := svc.Get(context.Background(), "u", "local-1")
	require.NoError(t, err)
	require.NotNil(t, view.Interject)
	assert.True(t, view.Interject.Enabled)
	assert.Nil(t, view.Interject.HoldUntil)
	assert.Empty(t, view.Interject.HoldNoticeID)
	assert.Zero(t, store.holdCalls, "没有未到期的挂起时不查挂起提醒")
}

// TestGet_Interject_DegradesOnQueryError 查询失败不拖垮详情（票 67 审查）：
// 解析本机行或挂起提醒的查询出错时记 Warn 日志、interject 置为不可插话
// （enabled=false、其余字段为空），详情照常返回。
func TestGet_Interject_DegradesOnQueryError(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	t.Run("挂起提醒查询失败", func(t *testing.T) {
		buf.Reset()
		store := &fakeStore{
			detail:  hookView("local-1", "key-1", untilAt(5*time.Minute)),
			holdErr: services.NewError(500, model.CodeInternal, "boom"),
		}
		svc := servicessessions.New(servicessessions.Config{
			Clock:    clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
			Sessions: store, Instructions: store, Events: store, Holds: store, Log: logger,
		})

		view, _, err := svc.Get(context.Background(), "u", "local-1")
		require.NoError(t, err, "详情照常返回")
		require.NotNil(t, view.Interject)
		assert.False(t, view.Interject.Enabled, "查询失败按不可插话处理")
		assert.Empty(t, view.Interject.LocalSessionID)
		assert.Empty(t, view.Interject.State)
		assert.Nil(t, view.Interject.HoldUntil)
		assert.Empty(t, view.Interject.HoldNoticeID)
		assert.Contains(t, buf.String(), "level=WARN", "记一条 Warn 日志")
		assert.Contains(t, buf.String(), "interject")
	})

	t.Run("本机行查询失败", func(t *testing.T) {
		buf.Reset()
		store := &fakeStore{
			detail:      followView("row-follow", "key-1"),
			hookRowsErr: services.NewError(500, model.CodeInternal, "boom"),
		}
		svc := servicessessions.New(servicessessions.Config{
			Clock:    clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
			Sessions: store, Instructions: store, Events: store, Holds: store, Log: logger,
		})

		view, _, err := svc.Get(context.Background(), "u", "row-follow")
		require.NoError(t, err, "详情照常返回")
		require.NotNil(t, view.Interject)
		assert.False(t, view.Interject.Enabled)
		assert.Empty(t, view.Interject.LocalSessionID)
		assert.Nil(t, view.Interject.HoldUntil)
		assert.Empty(t, view.Interject.HoldNoticeID)
		assert.Contains(t, buf.String(), "level=WARN", "记一条 Warn 日志")
		assert.Contains(t, buf.String(), "interject")
	})
}

// TestGet_Interject_RevokedHookTokenNotInterjectable 票 68 收尾审查：撤销
// hooks 接入码后，详情的插话块降级 enabled=false（TokenPurposeByID 过滤
// revoked → 空串 → default 分支）。
func TestGet_Interject_RevokedHookTokenNotInterjectable(t *testing.T) {
	store := &fakeStore{
		detail: &model.ClaudeSessionView{
			ClaudeSession: model.ClaudeSession{
				ID: "local-revoked", SessionKey: "key-1", State: model.ClaudeSessionStateRunning,
			},
			TokenName:    "",
			TokenPurpose: "", // 撤销后 TokenPurposeByID 返回空串 → 视图里用途为空
		},
		hookRows: []model.ClaudeSession{{ID: "local-other", State: model.ClaudeSessionStateRunning}},
	}
	svc := servicessessions.New(servicessessions.Config{
		Clock:    clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Sessions: store, Instructions: store, Events: store, Holds: store,
	})

	view, _, err := svc.Get(context.Background(), "u", "local-revoked")
	require.NoError(t, err)
	require.NotNil(t, view.Interject)
	assert.False(t, view.Interject.Enabled, "撤销的 hooks 接入码不可插话")
	assert.Empty(t, view.Interject.LocalSessionID)
}

// TestGet_Interject_RevokedHookTokenFollowRowNotInterjectable 票 71 端到端
// 重验：页面打开的是跟随行（view_only=true）时，撤销 hooks 接入码后
// interject 块也必须降级 enabled=false（ListHookRowsBySessionKey 只回
// 仍有效接入码的本机行）。
func TestGet_Interject_RevokedHookTokenFollowRowNotInterjectable(t *testing.T) {
	store := &fakeStore{
		detail: followView("row-follow-revoked", "key-revoked"),
		hookRows: []model.ClaudeSession{{
			ID: "local-revoked-hook", APITokenID: "tok-hooks-revoked",
			SessionKey: "key-revoked", State: model.ClaudeSessionStateRunning,
		}},
		revokedTokens: map[string]bool{"tok-hooks-revoked": true},
	}
	svc := servicessessions.New(servicessessions.Config{
		Clock:    clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Sessions: store, Instructions: store, Events: store, Holds: store,
	})

	view, _, err := svc.Get(context.Background(), "u", "row-follow-revoked")
	require.NoError(t, err)
	require.NotNil(t, view.Interject)
	assert.False(t, view.Interject.Enabled, "撤销 hooks 接入码后跟随行页面不可插话")
	assert.Empty(t, view.Interject.LocalSessionID)
	assert.Empty(t, view.Interject.State)
	assert.Nil(t, view.Interject.HoldUntil)
	assert.Empty(t, view.Interject.HoldNoticeID)

	// 未撤销（接入码仍有效）时同一路径照常可插话。
	store.revokedTokens = nil
	view, _, err = svc.Get(context.Background(), "u", "row-follow-revoked")
	require.NoError(t, err)
	require.NotNil(t, view.Interject)
	assert.True(t, view.Interject.Enabled, "有效的 hooks 接入码照常可插话")
	assert.Equal(t, "local-revoked-hook", *localIDOf(view.Interject))
}

// TestGet_Interject_DeletedHookTokenNotInterjectable 接入码已被删除的本机行
// （Token 用途查不到 → 空串）：与插话接口的 409 一致，详情判为不可插话，
// 不去按会话键找别的 hooks 行。
func TestGet_Interject_DeletedHookTokenNotInterjectable(t *testing.T) {
	store := &fakeStore{
		detail: &model.ClaudeSessionView{
			ClaudeSession: model.ClaudeSession{ID: "local-deleted", SessionKey: "key-1", State: model.ClaudeSessionStateRunning},
			TokenPurpose:  "",
		},
		hookRows: []model.ClaudeSession{{ID: "local-other", State: model.ClaudeSessionStateRunning}},
	}
	svc := servicessessions.New(servicessessions.Config{
		Clock:    clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Sessions: store, Instructions: store, Events: store, Holds: store,
	})

	view, _, err := svc.Get(context.Background(), "u", "local-deleted")
	require.NoError(t, err)
	require.NotNil(t, view.Interject)
	assert.False(t, view.Interject.Enabled, "接入码已删除的本机行不可插话")
	assert.Empty(t, view.Interject.LocalSessionID)
	assert.Zero(t, store.hookRowsCalls, "非只读行不按会话键找别处本机行")
}

// strings 引用占位（日志断言用）。
var _ = strings.Contains

// TestGet_Interject_FollowRowWithLocal 跟随行页面且同键有本机行：本机行 ID
// 指向清单里最新的一条，状态按 EffectiveSessionState 校正。
func TestGet_Interject_FollowRowWithLocal(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store := &fakeStore{
		detail: followView("row-follow", "key-1"),
		hookRows: []model.ClaudeSession{
			{ID: "local-new", State: model.ClaudeSessionStateIdle, CreatedAt: now},
			{ID: "local-old", State: model.ClaudeSessionStateRunning, CreatedAt: now.Add(-time.Hour)},
		},
	}
	svc := servicessessions.New(servicessessions.Config{
		Clock:    clock.NewFake(now),
		Sessions: store, Instructions: store, Events: store, Holds: store,
	})

	view, _, err := svc.Get(context.Background(), "u", "row-follow")
	require.NoError(t, err)
	require.NotNil(t, view.Interject)
	assert.True(t, view.Interject.Enabled)
	assert.Equal(t, "local-new", *localIDOf(view.Interject), "同键多行取最新一条")
	assert.Equal(t, model.ClaudeSessionStateIdle, *stateOf(view.Interject))
}

// TestGet_Interject_FollowRowWithoutLocal 跟随行页面且同键没有本机行：
// enabled=false，其余字段为空——没有 hook 就没有送达时机。
func TestGet_Interject_FollowRowWithoutLocal(t *testing.T) {
	store := &fakeStore{detail: followView("row-follow", "key-none")}
	svc := servicessessions.New(servicessessions.Config{
		Clock:    clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Sessions: store, Instructions: store, Events: store, Holds: store,
	})

	view, _, err := svc.Get(context.Background(), "u", "row-follow")
	require.NoError(t, err)
	require.NotNil(t, view.Interject)
	assert.False(t, view.Interject.Enabled)
	assert.Empty(t, view.Interject.LocalSessionID)
	assert.Empty(t, view.Interject.State)
	assert.Nil(t, view.Interject.HoldUntil)
	assert.Empty(t, view.Interject.HoldNoticeID)
}

// TestGet_Interject_AgentRowNil 已接管的代理行（view_only=false）在驱动中
// （running/waiting）不适用：整块为 nil。
func TestGet_Interject_AgentRowNil(t *testing.T) {
	store := &fakeStore{detail: &model.ClaudeSessionView{
		ClaudeSession: model.ClaudeSession{ID: "row-agent", State: model.ClaudeSessionStateRunning},
		TokenPurpose:  model.APITokenPurposeAgent,
	}}
	svc := servicessessions.New(servicessessions.Config{
		Clock:    clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Sessions: store, Instructions: store, Events: store, Holds: store,
	})

	view, _, err := svc.Get(context.Background(), "u", "row-agent")
	require.NoError(t, err)
	assert.Nil(t, view.Interject)
}

// TestGet_Interject_TakenOverRowNotDriving 票 68 审查第 13 条：非只读的
// 代理行（接管行 view_only=false）在 idle/ended（没在驱动）且同键有本机
// 主行时，interject 块按本机主行给出（enabled、local_session_id、状态）；
// 同键没有本机主行时 enabled=false；有本机主行时可插话且不依赖子代理行。
func TestGet_Interject_TakenOverRowNotDriving(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	endedAt := now.Add(-time.Minute)
	cases := []struct {
		name      string
		state     string
		endedAt   *time.Time
		wantState string
	}{
		{name: "idle 接管行", state: model.ClaudeSessionStateIdle, wantState: model.ClaudeSessionStateIdle},
		{name: "ended 接管行", state: model.ClaudeSessionStateRunning, endedAt: &endedAt, wantState: model.ClaudeSessionStateEnded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{
				detail: &model.ClaudeSessionView{
					ClaudeSession: model.ClaudeSession{
						ID: "row-taken", SessionKey: "key-1", State: tc.state,
						EndedAt: tc.endedAt, ViewOnly: false,
					},
					TokenPurpose: model.APITokenPurposeAgent,
				},
				hookRows: []model.ClaudeSession{
					// 子代理行排在前面也不该被选中。
					{ID: "sub-row", SessionKey: "key-1", AgentID: "agent-sub", State: model.ClaudeSessionStateRunning, CreatedAt: now},
					{ID: "local-main", SessionKey: "key-1", State: model.ClaudeSessionStateIdle, CreatedAt: now.Add(-time.Second)},
				},
			}
			svc := servicessessions.New(servicessessions.Config{
				Clock:    clock.NewFake(now),
				Sessions: store, Instructions: store, Events: store, Holds: store,
			})
			view, _, err := svc.Get(context.Background(), "u", "row-taken")
			require.NoError(t, err)
			require.NotNil(t, view.Interject, "没在驱动的接管行按本机主行给出插话块")
			assert.True(t, view.Interject.Enabled)
			assert.Equal(t, "local-main", *localIDOf(view.Interject), "本机主行（跳过子代理行）")
			assert.Equal(t, model.ClaudeSessionStateIdle, *stateOf(view.Interject), "state 取本机主行的校正后状态")
		})
	}

	t.Run("没在驱动但同键没有本机主行", func(t *testing.T) {
		store := &fakeStore{detail: &model.ClaudeSessionView{
			ClaudeSession: model.ClaudeSession{ID: "row-taken", SessionKey: "key-none", State: model.ClaudeSessionStateIdle},
			TokenPurpose:  model.APITokenPurposeAgent,
		}}
		svc := servicessessions.New(servicessessions.Config{
			Clock:    clock.NewFake(now),
			Sessions: store, Instructions: store, Events: store, Holds: store,
		})
		view, _, err := svc.Get(context.Background(), "u", "row-taken")
		require.NoError(t, err)
		require.NotNil(t, view.Interject)
		assert.False(t, view.Interject.Enabled, "没有本机主行时不可插话")
	})

	t.Run("运行中的接管行仍为 null", func(t *testing.T) {
		store := &fakeStore{
			detail: &model.ClaudeSessionView{
				ClaudeSession: model.ClaudeSession{ID: "row-taken", SessionKey: "key-1", State: model.ClaudeSessionStateWaiting},
				TokenPurpose:  model.APITokenPurposeAgent,
			},
			hookRows: []model.ClaudeSession{{ID: "local-main", SessionKey: "key-1", State: model.ClaudeSessionStateRunning}},
		}
		svc := servicessessions.New(servicessessions.Config{
			Clock:    clock.NewFake(now),
			Sessions: store, Instructions: store, Events: store, Holds: store,
		})
		view, _, err := svc.Get(context.Background(), "u", "row-taken")
		require.NoError(t, err)
		assert.Nil(t, view.Interject, "在驱动的接管行仍不适用插话")
	})
}

// TestGet_Interject_HoldsAbsent 缺省 Holds（最小装配）：enabled 照常判定，
// hold_until 来自行上的 followup_until 照常给，hold_notice_id 恒空。
func TestGet_Interject_HoldsAbsent(t *testing.T) {
	store := &fakeStore{detail: hookView("local-1", "key-1", untilAt(time.Minute))}
	svc := servicessessions.New(servicessessions.Config{
		Clock:    clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Sessions: store, Instructions: store, Events: store,
	})

	view, _, err := svc.Get(context.Background(), "u", "local-1")
	require.NoError(t, err)
	require.NotNil(t, view.Interject)
	assert.True(t, view.Interject.Enabled)
	require.NotNil(t, view.Interject.HoldUntil, "hold_until 来自行上的 followup_until")
	assert.Empty(t, view.Interject.HoldNoticeID, "缺省 Holds 时不给挂起提醒 ID")
}

// localIDOf / stateOf 取视图字段的指针（断言辅助）。
func localIDOf(v *model.InterjectView) *string { return &v.LocalSessionID }
func stateOf(v *model.InterjectView) *string   { return &v.State }
