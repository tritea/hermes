package sessions_test

import (
	"context"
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
}

// FollowRowIDOfLocal 是详情读取本机行跟随行 ID 的记录型假实现（票 65）。
func (f *fakeStore) FollowRowIDOfLocal(_ context.Context, _, _ string) (string, error) {
	f.followCalls++
	return f.followRowID, nil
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
