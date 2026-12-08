// 会话视图服务的计数与校正用例（票 06，spec 4.4）：List 与 Get 都要带
// pending_requests 计数、state 按读视图校正；计数失败让接口失败；计数
// 依赖缺省（nil）时视图原样返回。纯函数规则由 effective_state_test.go
// 覆盖，这里只覆盖服务的编排（批次数数、拷贝语义与错误传播）。
package sessions_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	servicessessions "git.podcode.net/podcode/hermes/services/sessions"
)

// fakeCounter 是记录型计数仓储：返回预置计数，可注入失败。
type fakeCounter struct {
	counts map[string]int64
	ids    []string
	err    error
}

func (f *fakeCounter) CountPendingBySessions(_ context.Context, _ string, ids []string) (map[string]int64, error) {
	f.ids = append([]string(nil), ids...) // 记录入参快照，断言批量条件
	if f.err != nil {
		return nil, f.err
	}
	return f.counts, nil
}

// TestList_CorrectsStateAndCounts 列表编排：一条批量计数、逐条校正、
// 计数进视图副本（不改仓储返回的元素）。
func TestList_CorrectsStateAndCounts(t *testing.T) {
	ended := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	store := &fakeStore{views: []model.ClaudeSessionView{
		{ClaudeSession: model.ClaudeSession{ID: "sess-1", State: model.ClaudeSessionStateRunning}},
		// 存值 waiting 但无 pending：读视图必须给 running。
		{ClaudeSession: model.ClaudeSession{ID: "sess-2", State: model.ClaudeSessionStateWaiting}},
		// ended_at 非空：读视图必须给 ended。
		{ClaudeSession: model.ClaudeSession{ID: "sess-3", State: model.ClaudeSessionStateIdle,
			EndedAt: &ended}},
		// pending 压过 ended_at。
		{ClaudeSession: model.ClaudeSession{ID: "sess-4", State: model.ClaudeSessionStateRunning,
			EndedAt: &ended}},
	}, total: 4}
	counter := &fakeCounter{counts: map[string]int64{"sess-1": 2, "sess-4": 1}}
	svc := servicessessions.New(servicessessions.Config{
		Clock:        clock.NewFake(time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)),
		Sessions:     store,
		Instructions: nil, // 本用例不读排队数
		Events:       store,
		Pending:      counter,
	})

	views, total, err := svc.List(context.Background(), "u", servicessessions.ListInput{})
	require.NoError(t, err)
	assert.Equal(t, int64(4), total)
	require.Len(t, views, 4)

	assert.Equal(t, []string{"sess-1", "sess-2", "sess-3", "sess-4"}, counter.ids,
		"按页批量计数，一条 GROUP BY（不逐会话 N+1）")
	assert.Equal(t, model.ClaudeSessionStateWaiting, views[0].ClaudeSession.State, "有 pending 就是 waiting")
	assert.Equal(t, int64(2), views[0].PendingRequests)
	assert.Equal(t, model.ClaudeSessionStateRunning, views[1].ClaudeSession.State, "存 waiting 但无 pending 是 running")
	assert.Equal(t, int64(0), views[1].PendingRequests)
	assert.Equal(t, model.ClaudeSessionStateEnded, views[2].ClaudeSession.State, "ended_at 非空就是 ended")
	// pending 与 ended_at 并存时按规则次序 pending 优先。
	assert.Equal(t, model.ClaudeSessionStateWaiting, views[3].ClaudeSession.State, "pending 压过 ended_at")
	assert.Equal(t, int64(1), views[3].PendingRequests)
}

// TestGet_CorrectsStateAndCounts 详情编排：与列表同一规则，只传一个 ID。
func TestGet_CorrectsStateAndCounts(t *testing.T) {
	store := &fakeStore{detail: &model.ClaudeSessionView{
		ClaudeSession: model.ClaudeSession{ID: "sess-1", State: model.ClaudeSessionStateRunning},
	}, queued: 3}
	counter := &fakeCounter{counts: map[string]int64{"sess-1": 4}}
	svc := servicessessions.New(servicessessions.Config{
		Clock:        clock.NewFake(time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)),
		Sessions:     store,
		Instructions: store,
		Events:       store,
		Pending:      counter,
	})

	view, queued, err := svc.Get(context.Background(), "u", "sess-1")
	require.NoError(t, err)
	assert.Equal(t, int64(3), queued)
	assert.Equal(t, model.ClaudeSessionStateWaiting, view.ClaudeSession.State, "详情与列表同一校正")
	assert.Equal(t, int64(4), view.PendingRequests)
	assert.Equal(t, []string{"sess-1"}, counter.ids, "详情复用同一计数方法")
}

// TestList_CountFailureFailsRequest 计数失败让接口失败，不静默成 0。
func TestList_CountFailureFailsRequest(t *testing.T) {
	store := &fakeStore{
		views:  []model.ClaudeSessionView{{ClaudeSession: model.ClaudeSession{ID: "sess-1"}}},
		detail: &model.ClaudeSessionView{ClaudeSession: model.ClaudeSession{ID: "sess-1"}},
	}
	counter := &fakeCounter{err: errors.New("db down")}
	svc := servicessessions.New(servicessessions.Config{
		Clock:        clock.NewFake(time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)),
		Sessions:     store,
		Instructions: store, // Get 还要数排队指令，fakeStore 兼任
		Events:       store,
		Pending:      counter,
	})

	_, _, err := svc.List(context.Background(), "u", servicessessions.ListInput{})
	require.Error(t, err, "计数失败不得静默降级为 0")
	assert.Contains(t, err.Error(), "failed to count pending requests")

	_, _, err = svc.Get(context.Background(), "u", "sess-1")
	require.Error(t, err, "详情同样让接口失败")
}

// TestList_NilPendingSkipsCorrection 计数依赖缺省（nil）时视图原样返回：
// 没有计数就没有校正依据；生产装配恒有，缺省只在单元测试里出现。
func TestList_NilPendingSkipsCorrection(t *testing.T) {
	ended := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	store := &fakeStore{views: []model.ClaudeSessionView{
		// 存值 waiting、无计数依据：不校正（原样 waiting）。
		{ClaudeSession: model.ClaudeSession{ID: "sess-1", State: model.ClaudeSessionStateWaiting}},
		// ended_at 非空、无计数依据：也不校正。
		{ClaudeSession: model.ClaudeSession{ID: "sess-2", State: model.ClaudeSessionStateIdle, EndedAt: &ended}},
	}, total: 2}
	svc := servicessessions.New(servicessessions.Config{
		Clock:    clock.NewFake(time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)),
		Sessions: store,
		Events:   store,
	})

	views, total, err := svc.List(context.Background(), "u", servicessessions.ListInput{})
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	assert.Equal(t, model.ClaudeSessionStateWaiting, views[0].ClaudeSession.State, "缺省计数仓储时不校正")
	assert.Equal(t, model.ClaudeSessionStateIdle, views[1].ClaudeSession.State, "缺省计数仓储时不校正")
}
