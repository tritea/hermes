// 一轮结束提醒的迁移判定（票 06，TDD）：只有 running/waiting→idle 才提醒。
// 包内白盒——这个判定是“重连重报不刷提醒”的唯一出处，必须有表驱动覆盖。
package agentserver

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
)

func TestShouldNotifyTurnFinished(t *testing.T) {
	cases := []struct {
		name  string
		prior string
		next  string
		want  bool
	}{
		{"running→idle 一轮完成", model.ClaudeSessionStateRunning, model.ClaudeSessionStateIdle, true},
		{"waiting→idle 等待后完成", model.ClaudeSessionStateWaiting, model.ClaudeSessionStateIdle, true},
		{"idle→idle 重报", model.ClaudeSessionStateIdle, model.ClaudeSessionStateIdle, false},
		{"ended→idle 重连纠正离线标记", model.ClaudeSessionStateEnded, model.ClaudeSessionStateIdle, false},
		{"空 prior→idle（行状态未知）", "", model.ClaudeSessionStateIdle, false},
		{"running→running 不提醒", model.ClaudeSessionStateRunning, model.ClaudeSessionStateRunning, false},
		{"idle→running 不提醒", model.ClaudeSessionStateIdle, model.ClaudeSessionStateRunning, false},
		{"running→ended 不提醒", model.ClaudeSessionStateRunning, model.ClaudeSessionStateEnded, false},
		{"waiting→running 不提醒", model.ClaudeSessionStateWaiting, model.ClaudeSessionStateRunning, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, shouldNotifyTurnFinished(tc.prior, tc.next))
		})
	}
}

// TestShouldNotifyTurnFinish 一轮结束提醒的在场判定（票 14，TDD）：间隔
// （本轮结束 − 最后一条 user 消息）大于阈值才提醒；等于阈值按“在场”抑制
// （票面：> 提醒、≤ 抑制）；阈值 0（或负值的防御）全部提醒；间隔为负
// （user 消息时间戳来自代理时钟、晚于服务端时钟）按“刚刚发言”抑制。
// 纯函数，表驱动覆盖。用时长而不是整型分钟数：整型截断会把 10 分 01 秒
// 错判成 10 分，恰好压线时语义就反了。
func TestShouldNotifyTurnFinish(t *testing.T) {
	minute := time.Minute
	cases := []struct {
		name            string
		idle            time.Duration
		thresholdMinute int
		want            bool
	}{
		{"阈值 0：全部提醒（间隔 0）", 0, 0, true},
		{"阈值 0：全部提醒（间隔再长也提醒）", 30 * minute, 0, true},
		{"负值阈值防御：全部提醒", 0, -1, true},
		{"间隔小于阈值：在场抑制", 9 * minute, 10, false},
		{"间隔压线差一秒：在场抑制", 10*minute - time.Second, 10, false},
		{"间隔等于阈值：抑制（票面 ≤ 抑制）", 10 * minute, 10, false},
		{"间隔刚过阈值：提醒", 10*minute + time.Second, 10, true},
		{"间隔远超阈值：提醒", 2 * time.Hour, 10, true},
		{"间隔为负（代理时钟略超前）：按刚发言抑制", -30 * time.Second, 10, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, shouldNotifyTurnFinish(tc.idle, tc.thresholdMinute))
		})
	}
}

// stateTestSessions 是白盒用例的行读取假实现（AgentSessionReader）。
type stateTestSessions struct {
	rows map[string]model.ClaudeSession
}

func (f *stateTestSessions) GetOwnedSession(_ context.Context, userID, rowID string) (*model.ClaudeSession, error) {
	row, ok := f.rows[rowID]
	if !ok || row.UserID != userID {
		return nil, model.ErrNotFound
	}
	out := row
	return &out, nil
}

func (f *stateTestSessions) TokenPurposeByID(_ context.Context, _, _ string) (string, error) {
	return model.APITokenPurposeHooks, nil
}

type stateCallRecord struct {
	rowID      string
	sessionKey string
	state      string
	endedAt    *time.Time
}

type stateCombinedCall struct {
	rowID      string
	sessionKey string
	state      string
	endedAt    *time.Time
	title      *string
}

// stateTestWriter 是白盒用例的状态写入假实现：记录普通更新、合并更新
// （去只读标记 + 同步标题 + 写状态）与不应再被单独调用的 ClearViewOnly；
// 可选共享 rows 映射以验证失败时不留下改了一半的行。
type stateTestWriter struct {
	clearCalls []string
	updates    []stateCallRecord
	combined   []stateCombinedCall
	updateErr  map[string]error
	rows       map[string]model.ClaudeSession
}

func (w *stateTestWriter) UpdateAgentSessionState(_ context.Context, _ string, rowID, sessionKey, state string, endedAt *time.Time) error {
	w.updates = append(w.updates, stateCallRecord{rowID: rowID, sessionKey: sessionKey, state: state, endedAt: endedAt})
	if err := w.updateErr[rowID]; err != nil {
		return err
	}
	if w.rows != nil {
		row := w.rows[rowID]
		row.State = state
		if sessionKey != "" {
			row.SessionKey = sessionKey
		}
		row.EndedAt = endedAt
		w.rows[rowID] = row
	}
	return nil
}

func (w *stateTestWriter) UpdateAgentSessionStateFromViewOnly(_ context.Context, _ string, rowID, sessionKey, state string, endedAt *time.Time, title *string) error {
	w.combined = append(w.combined, stateCombinedCall{
		rowID: rowID, sessionKey: sessionKey, state: state, endedAt: endedAt, title: title,
	})
	if err := w.updateErr[rowID]; err != nil {
		return err
	}
	if w.rows != nil {
		row := w.rows[rowID]
		row.State = state
		if sessionKey != "" {
			row.SessionKey = sessionKey
		}
		row.EndedAt = endedAt
		row.ViewOnly = false
		if title != nil {
			row.Title = *title
		}
		w.rows[rowID] = row
	}
	return nil
}

func (w *stateTestWriter) EndActiveSessionsByToken(_ context.Context, _ string, _ time.Time) ([]model.ClaudeSession, error) {
	return nil, nil
}

func (w *stateTestWriter) ClearViewOnly(_ context.Context, _, rowID string, _ *string) error {
	w.clearCalls = append(w.clearCalls, rowID)
	return nil
}

// TestHandleSessionState_ClearsViewOnlyOnSpawn 票 65：只读跟随行第一次收到
// 代理上报的非 ended 状态（spawning）时，去掉 view_only、同步本机行标题与
// 写入新状态合并成一次更新；ended 重报不清标记。
func TestHandleSessionState_ClearsViewOnlyOnSpawn(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := map[string]model.ClaudeSession{
		"local-1": {
			ID: "local-1", UserID: "user-1", Title: "本机当前标题",
			State: model.ClaudeSessionStateRunning,
		},
		"row-view": {
			ID: "row-view", UserID: "user-1", APITokenID: "tok-1",
			SessionKey: "key-old", State: model.ClaudeSessionStateEnded,
			ViewOnly: true, FollowsSessionID: "local-1",
		},
		"row-view-no-link": {
			ID: "row-view-no-link", UserID: "user-1", APITokenID: "tok-1",
			SessionKey: "key-entry", State: model.ClaudeSessionStateEnded,
			ViewOnly: true,
		},
	}
	sessions := &stateTestSessions{rows: rows}
	states := &stateTestWriter{rows: rows}
	svc := &Service{
		clock:    clock.NewFake(base),
		sessions: sessions,
		states:   states,
		log:      slog.Default(),
	}
	ctx := context.Background()
	tok := model.APIToken{ID: "tok-1", UserID: "user-1"}
	watermark := int64(0)

	// spawning：一次合并更新（去标记 + 标题 + 状态）。
	frame := Frame{
		Type: FrameSessionState, Seq: 1, SessionRowID: "row-view",
		ClaudeSessionID: "key-new", State: SessionStateSpawning,
	}
	require.Nil(t, svc.handleSessionState(ctx, tok, frame, &watermark))
	assert.Empty(t, states.clearCalls, "不再先单独清标记")
	require.Len(t, states.combined, 1)
	assert.Equal(t, "row-view", states.combined[0].rowID)
	require.NotNil(t, states.combined[0].title)
	assert.Equal(t, "本机当前标题", *states.combined[0].title, "同步本机行当前标题")
	assert.Equal(t, "key-new", states.combined[0].sessionKey)
	assert.Equal(t, model.ClaudeSessionStateRunning, states.combined[0].state)
	assert.Empty(t, states.updates, "走合并更新，不再走普通更新")
	assert.False(t, rows["row-view"].ViewOnly, "标记一次清掉")
	assert.Equal(t, "本机当前标题", rows["row-view"].Title)
	assert.Equal(t, int64(1), watermark)

	// ended 重报（exited）：已是普通行，走普通更新，不清标记。
	frame2 := Frame{
		Type: FrameSessionState, Seq: 2, SessionRowID: "row-view",
		ClaudeSessionID: "key-new", State: SessionStateExited,
	}
	require.Nil(t, svc.handleSessionState(ctx, tok, frame2, &watermark))
	assert.Len(t, states.clearCalls, 0)
	assert.Len(t, states.combined, 1, "ended 重报不再去标记")
	require.Len(t, states.updates, 1)
	assert.Equal(t, model.ClaudeSessionStateEnded, states.updates[0].state)

	// 无关联的跟随行（电脑条目）：合并更新时 title 为 nil。
	frame3 := Frame{
		Type: FrameSessionState, Seq: 3, SessionRowID: "row-view-no-link",
		ClaudeSessionID: "key-entry", State: SessionStateRunning,
	}
	require.Nil(t, svc.handleSessionState(ctx, tok, frame3, &watermark))
	require.Len(t, states.combined, 2)
	assert.Equal(t, "row-view-no-link", states.combined[1].rowID)
	assert.Nil(t, states.combined[1].title, "电脑条目没有本机标题可同步")
	assert.False(t, rows["row-view-no-link"].ViewOnly)
}

// TestHandleSessionState_ViewOnlyUpdateFailureKeepsRowViewOnly 票 65 审查：
// 合并更新失败时行原样保留（仍只读、仍已结束），不会出现“view_only 为假且
// 已结束”的空白远程对话进列表。
func TestHandleSessionState_ViewOnlyUpdateFailureKeepsRowViewOnly(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := map[string]model.ClaudeSession{
		"local-1": {ID: "local-1", UserID: "user-1", Title: "本机当前标题"},
		"row-view": {
			ID: "row-view", UserID: "user-1", APITokenID: "tok-1",
			SessionKey: "key-old", State: model.ClaudeSessionStateEnded,
			ViewOnly: true, FollowsSessionID: "local-1",
		},
	}
	states := &stateTestWriter{rows: rows, updateErr: map[string]error{"row-view": errors.New("db down")}}
	svc := &Service{clock: clock.NewFake(base), sessions: &stateTestSessions{rows: rows}, states: states, log: slog.Default()}
	ctx := context.Background()
	tok := model.APIToken{ID: "tok-1", UserID: "user-1"}
	watermark := int64(0)

	errFrame := svc.handleSessionState(ctx, tok, Frame{
		Type: FrameSessionState, Seq: 1, SessionRowID: "row-view",
		ClaudeSessionID: "key-new", State: SessionStateSpawning,
	}, &watermark)
	require.NotNil(t, errFrame)
	assert.Equal(t, FrameError, errFrame.Type)
	assert.Equal(t, "internal", errFrame.Error)
	assert.Len(t, states.combined, 1, "只尝试一次合并更新")
	assert.Empty(t, states.clearCalls, "失败时没有单独清过标记")
	assert.True(t, rows["row-view"].ViewOnly, "行仍为只读")
	assert.Equal(t, model.ClaudeSessionStateEnded, rows["row-view"].State, "行仍为已结束")
}
