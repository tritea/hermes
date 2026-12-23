// 空闲退场的行状态收敛用例（票 75 阶段 B + 审查补强，TDD）：exited +
// reason=idle 收敛为 idle（不写 ended_at、不发“已结束”事件，行留在“打开
// 着的对话”组）；普通 exited（缺省/未知 reason）行为完全不变；老代理不带
// reason → 老行为；已被结束的行（prior=ended）不被迟到的空闲退场帧复活。
package agentserver

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/realtime"
)

// recordingFeed 是收敛用例的事件记录（FeedAppender 假实现）：断言空闲退场
// 收敛零事件（不发 agent.session_ended、也不发 turn_finished 类事件）。
type recordingFeed struct {
	mu     sync.Mutex
	events []model.UserEvent
}

func (f *recordingFeed) Append(_ context.Context, userID string, typ model.UserEventType, refID string, payload map[string]any) (model.UserEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, model.UserEvent{UserID: userID, Type: string(typ), RefID: refID, Payload: payload})
	return model.UserEvent{UserID: userID, Type: string(typ), RefID: refID, Payload: payload}, nil
}

func (f *recordingFeed) snapshot() []model.UserEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]model.UserEvent, len(f.events))
	copy(out, f.events)
	return out
}

// idleExitHarness 是收敛用例的最小宿主：行读取/写入假实现 + 记录型 feed +
// 总线（断言“零事件”同时覆盖 feed 落库与 bus 唤醒两条通道）。
type idleExitHarness struct {
	svc    *Service
	states *stateTestWriter
	feed   *recordingFeed
	sub    *realtime.Subscription
}

func newIdleExitHarness(t *testing.T, rows map[string]model.ClaudeSession, base time.Time) *idleExitHarness {
	states := &stateTestWriter{rows: rows}
	feed := &recordingFeed{}
	bus := realtime.NewBus()
	svc := &Service{
		clock:    clock.NewFake(base),
		sessions: &stateTestSessions{rows: rows},
		states:   states,
		feed:     feed,
		bus:      bus,
		log:      slog.Default(),
	}
	h := &idleExitHarness{svc: svc, states: states, feed: feed, sub: bus.Subscribe("user-1")}
	t.Cleanup(h.sub.Close)
	return h
}

// requireNoEvents 断言零事件（feed 与 bus 两条通道都不发）。
func (h *idleExitHarness) requireNoEvents(t *testing.T, label string) {
	t.Helper()
	assert.Empty(t, h.feed.snapshot(), "%s：不得落任何用户事件", label)
	drained := 0
loop:
	for {
		select {
		case <-h.sub.C:
			drained++
		default:
			break loop
		}
	}
	assert.Zero(t, drained, "%s：不得发任何总线事件", label)
}

// TestIdleExitConverged 收敛判定的封闭条件（纯函数表驱动）：state 恰为
// exited 且 reason 词汇恰为 idle 才收敛；缺省与未知 reason 一律按老语义
// ended——未知值不当 idle 处理，宁可多结束不误留。
func TestIdleExitConverged(t *testing.T) {
	cases := []struct {
		name       string
		frameState string
		reason     string
		want       bool
	}{
		{"exited + idle：收敛 idle", SessionStateExited, SessionExitReasonIdle, true},
		{"exited + 缺省 reason：老语义 ended", SessionStateExited, "", false},
		{"exited + user：老语义 ended", SessionStateExited, "user", false},
		{"exited + 怪值：按老语义", SessionStateExited, "weird", false},
		{"idle + reason=idle：不参与收敛（只看 exited）", SessionStateIdle, SessionExitReasonIdle, false},
		{"error + reason=idle：按老语义 ended", SessionStateError, SessionExitReasonIdle, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, idleExitConverged(tc.frameState, tc.reason))
		})
	}
}

// idleExitRows 是收敛用例的行材料。
func idleExitRows(prior string) map[string]model.ClaudeSession {
	return map[string]model.ClaudeSession{
		"row-open": {
			ID: "row-open", UserID: "user-1", APITokenID: "tok-1",
			SessionKey: "key-1", State: prior,
		},
	}
}

// ①exited + reason=idle：行收敛 idle、不写 ended_at、零事件（不发
// agent.session_ended，也不重复发 turn_finished——迁移判定只看
// running/waiting→ended/idle 的组合，prior=idle 是常态重报）。prior=running
// 的变体钉“收敛到 idle 不触发任何事件”。
func TestHandleSessionState_IdleExitKeepsRowOpen(t *testing.T) {
	for _, prior := range []string{model.ClaudeSessionStateIdle, model.ClaudeSessionStateRunning} {
		t.Run("prior="+prior, func(t *testing.T) {
			h := newIdleExitHarness(t, idleExitRows(prior), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
			ctx := context.Background()
			tok := model.APIToken{ID: "tok-1", UserID: "user-1"}
			watermark := int64(0)

			require.Nil(t, h.svc.handleSessionState(ctx, tok, Frame{
				Type: FrameSessionState, Seq: 1, SessionRowID: "row-open",
				ClaudeSessionID: "key-1", State: SessionStateExited,
				Reason: SessionExitReasonIdle,
			}, &watermark))

			require.Len(t, h.states.updates, 1)
			assert.Equal(t, model.ClaudeSessionStateIdle, h.states.updates[0].state, "空闲退场收敛为 idle")
			assert.Nil(t, h.states.updates[0].endedAt, "不写 ended_at")
			assert.Equal(t, model.ClaudeSessionStateIdle, h.states.rows["row-open"].State)
			assert.Nil(t, h.states.rows["row-open"].EndedAt)
			assert.Equal(t, int64(1), watermark, "合法帧照常推进水位")
			h.requireNoEvents(t, "空闲退场收敛")
		})
	}
}

// ②普通 exited 行为完全不变：缺省 reason 收敛 ended、记 ended_at 并发布
// agent.session_ended（既有路径，零事件断言的反向对照）；未知 reason 同样
// 按老语义。老代理不带 reason → 老行为。
func TestHandleSessionState_ExitedWithoutReasonStillEnds(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ctx := context.Background()
	tok := model.APIToken{ID: "tok-1", UserID: "user-1"}

	// 缺省 reason（老代理的帧形态）：逐字节不变。
	h := newIdleExitHarness(t, idleExitRows(model.ClaudeSessionStateIdle), base)
	watermark := int64(0)
	require.Nil(t, h.svc.handleSessionState(ctx, tok, Frame{
		Type: FrameSessionState, Seq: 1, SessionRowID: "row-open",
		ClaudeSessionID: "key-1", State: SessionStateExited,
	}, &watermark))
	require.Len(t, h.states.updates, 1)
	assert.Equal(t, model.ClaudeSessionStateEnded, h.states.updates[0].state)
	require.NotNil(t, h.states.updates[0].endedAt, "老语义记 ended_at")
	// prior=idle→ended：迁移判定不发已结束事件（只有 running/waiting→ended 才发）。
	h.requireNoEvents(t, "idle→ended")

	// running→ended 仍发布 agent.session_ended（既有路径未变，反向对照）。
	h2 := newIdleExitHarness(t, idleExitRows(model.ClaudeSessionStateRunning), base)
	watermark = 0
	require.Nil(t, h2.svc.handleSessionState(ctx, tok, Frame{
		Type: FrameSessionState, Seq: 1, SessionRowID: "row-open",
		ClaudeSessionID: "key-1", State: SessionStateExited,
	}, &watermark))
	assert.Equal(t, model.ClaudeSessionStateEnded, h2.states.updates[0].state)
	assert.Equal(t, 1, feedCountOfType(h2, model.UserEventAgentSessionEnded),
		"running→ended 仍发布 agent.session_ended")

	// 未知 reason：同样按老语义收敛 ended（不当 idle 处理）。
	h3 := newIdleExitHarness(t, idleExitRows(model.ClaudeSessionStateIdle), base)
	watermark = 0
	require.Nil(t, h3.svc.handleSessionState(ctx, tok, Frame{
		Type: FrameSessionState, Seq: 1, SessionRowID: "row-open",
		ClaudeSessionID: "key-1", State: SessionStateExited,
		Reason: "weird",
	}, &watermark))
	assert.Equal(t, model.ClaudeSessionStateEnded, h3.states.updates[0].state, "未知 reason 按老语义 ended")
}

// feedCountOfType 数 feed 里指定类型的事件条数。
func feedCountOfType(h *idleExitHarness, typ model.UserEventType) int {
	n := 0
	for _, ev := range h.feed.snapshot() {
		if model.UserEventType(ev.Type) == typ {
			n++
		}
	}
	return n
}

// ③审查守卫：已被用户/服务器结束的行（prior=ended）不被迟到的空闲退场帧
// 复活——exited+reason=idle 照老语义保持 ended（也覆盖重放帧）。
func TestHandleSessionState_IdleExitDoesNotReviveEndedRow(t *testing.T) {
	h := newIdleExitHarness(t, idleExitRows(model.ClaudeSessionStateEnded), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	ctx := context.Background()
	tok := model.APIToken{ID: "tok-1", UserID: "user-1"}
	watermark := int64(0)

	require.Nil(t, h.svc.handleSessionState(ctx, tok, Frame{
		Type: FrameSessionState, Seq: 1, SessionRowID: "row-open",
		ClaudeSessionID: "key-1", State: SessionStateExited,
		Reason: SessionExitReasonIdle,
	}, &watermark))

	require.Len(t, h.states.updates, 1)
	assert.Equal(t, model.ClaudeSessionStateEnded, h.states.updates[0].state, "ended 行不被空闲退场帧复活")
	require.NotNil(t, h.states.updates[0].endedAt, "ended_at 保持老语义")
	assert.Equal(t, int64(1), watermark)
}

// ④收敛语义下的 view_only：只读跟随行第一次收到空闲退场帧（接管后的行早
// 已去标记，这里是防御形态）也照非 ended 状态合并处理——收敛为 idle 属于
// “行开着”的状态，去只读标记的既有判定（非 ended 才去）不受影响。
func TestHandleSessionState_IdleExitOnViewOnlyRow(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := map[string]model.ClaudeSession{
		"local-1": {ID: "local-1", UserID: "user-1", Title: "本机当前标题"},
		"row-view": {
			ID: "row-view", UserID: "user-1", APITokenID: "tok-1",
			SessionKey: "key-old", State: model.ClaudeSessionStateIdle,
			ViewOnly: true, FollowsSessionID: "local-1",
		},
	}
	h := newIdleExitHarness(t, rows, base)
	ctx := context.Background()
	tok := model.APIToken{ID: "tok-1", UserID: "user-1"}
	watermark := int64(0)

	require.Nil(t, h.svc.handleSessionState(ctx, tok, Frame{
		Type: FrameSessionState, Seq: 1, SessionRowID: "row-view",
		ClaudeSessionID: "key-1", State: SessionStateExited,
		Reason: SessionExitReasonIdle,
	}, &watermark))

	require.Len(t, h.states.combined, 1, "收敛 idle 走合并更新（非 ended 状态）")
	assert.Equal(t, model.ClaudeSessionStateIdle, h.states.combined[0].state)
}
