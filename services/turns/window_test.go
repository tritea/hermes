package turns_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	servicesturns "git.podcode.net/podcode/hermes/services/turns"
)

// registerSession 登记一个会话（presence 已废除，最近本地提交时间不再
// 参与 Stop 判定；传 nil 即可）。
func registerSession(t *testing.T, h *harness, key string) model.ClaudeSession {
	t.Helper()
	return h.register(t, key, nil)
}

// TestWatchHoldInstructionArrives 挂起期间提交指令：Stop 回应 block 加固定
// 说明加正文，指令 claimed via=followup、关窗、会话回 running，待发通知
// 取消，提醒不标“等待已结束”。
func TestWatchHoldInstructionArrives(t *testing.T) {
	h := start(t)
	sess := registerSession(t, h, "sess-win")
	in := h.stopInput(sess, nil)
	done := h.stopAsync(in)

	// 挂起开出来后，用户从另一个入口提交指令（Create 的正常业务路径）。
	require.Eventually(t, func() bool {
		return h.sessionRow(t, sess.ID).FollowupUntil != nil
	}, 2*time.Second, 5*time.Millisecond, "值守挂起必须先开启")
	inst := h.enqueue(t, sess.ID, "把测试补完再停")

	res, ok := <-done
	require.True(t, ok, "挂起期间到达的指令必须唤醒调用")
	assert.Equal(t, model.HookResponseBlock, res.Response.Kind)
	encoded, err := model.EncodeHookResponse(res.Response)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"decision":"block"`)
	assert.Contains(t, string(encoded), "把测试补完再停")
	assert.NotContains(t, string(encoded), "hookSpecificOutput", "带指令续做不带决策字段（ADR-0004）")

	// 送达记录：via=followup、delivered_event_id 是这次入口记录。
	got := h.instructionRow(t, inst.ID)
	assert.Equal(t, model.InstructionStatusDelivered, got.Status)
	assert.Equal(t, model.InstructionDeliveredViaFollowup, got.DeliveredVia)
	assert.Equal(t, in.HookEventID, got.DeliveredEventID, "delivered_event_id 记这次入口记录")

	// 关窗、会话回 running；提醒不标等待已结束。
	row := h.sessionRow(t, sess.ID)
	assert.Equal(t, model.ClaudeSessionStateRunning, row.State)
	assert.Nil(t, row.FollowupUntil, "指令到达即关窗")
	assert.NotNil(t, h.noticeRow(t).HoldEndedAt, "指令续做即等待结束，提醒标为等待已结束")

	// 待发通知已取消。
	rows := h.outboxRows(t)
	require.NotEmpty(t, rows)
	for _, r := range rows {
		assert.Equal(t, model.OutboxStatusCancelled, r.Status, "指令续做时取消待发通知")
	}

	// 续做后的结束（ADR-0009）：仍要挂起并发第二条提醒——那一轮工作真正
	// 完成了，用户需要知道；挂起到点回空回应。
	h.Clock.Advance(time.Minute)
	next := h.stopInput(sess, func(p *model.StopPayload) { p.StopHookActive = true })
	doneNext := h.stopAsync(next)
	require.Eventually(t, func() bool {
		return h.sessionRow(t, sess.ID).FollowupUntil != nil
	}, 2*time.Second, 5*time.Millisecond, "续做后的结束也要重新开启挂起")
	// WHY 走 drainHold 而不是一把 Advance：FollowupUntil 落库先于计时器
	// 注册（holdStop 里 patchSession 在 clock.After 之前）， Eventually 看到
	// 挂起开出来时计时器可能还没登记，一把推到底就会永远等不到触发——
	// 小步推进等注册完成（与 helpers_test.go 的 drainHold 同一处理）。
	nextRes := drainHold(t, h, doneNext)
	assert.Equal(t, model.HookResponseEmpty, nextRes.Response.Kind)
	assert.Equal(t, model.HookOutcomeHeld, nextRes.Outcome)
	row = h.sessionRow(t, sess.ID)
	assert.Equal(t, model.ClaudeSessionStateIdle, row.State)
	assert.Nil(t, row.FollowupUntil, "挂起到点关闭窗口")
	var notices int64
	require.NoError(t, h.DB.Model(&model.Notice{}).Count(&notices).Error)
	assert.Equal(t, int64(2), notices, "续做后的结束再发一条提醒")
}

// TestWatchHoldWrongSessionWakeup 别的会话的指令到达（误唤醒）：
// 继续等，挂起到点回空回应并把提醒标为等待已结束。
func TestWatchHoldWrongSessionWakeup(t *testing.T) {
	h := start(t)
	sess := registerSession(t, h, "sess-a")
	other := registerSession(t, h, "sess-b")
	done := h.stopAsync(h.stopInput(sess, nil))
	require.Eventually(t, func() bool {
		return h.sessionRow(t, sess.ID).FollowupUntil != nil
	}, 2*time.Second, 5*time.Millisecond)

	// 别的会话来一条指令：唤醒但认领不到（认领按会话过滤）。
	h.enqueue(t, other.ID, "这是别的会话的指令")
	res := drainHold(t, h, done)
	assert.Equal(t, model.HookResponseEmpty, res.Response.Kind)
	assert.Equal(t, 1, int(h.queuedCount(t, other.ID)), "别的会话的指令不受影响")
	require.NotNil(t, h.noticeRow(t).HoldEndedAt, "挂起到点标等待已结束")
}

// TestWatchHoldCtxCancel 对端断开（Claude Code 超时或退出）：挂起随之
// 结束，回空回应，会话落回 idle，待发通知取消，提醒不标等待已结束。
func TestWatchHoldCtxCancel(t *testing.T) {
	h := start(t)
	sess := registerSession(t, h, "sess-cancel")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan servicesturns.StopResult, 1)
	go func() {
		res, err := h.Svc.HandleStop(ctx, h.stopInput(sess, nil))
		if err == nil {
			done <- res
		}
	}()
	require.Eventually(t, func() bool {
		return h.sessionRow(t, sess.ID).FollowupUntil != nil
	}, 2*time.Second, 5*time.Millisecond)
	cancel()
	select {
	case res := <-done:
		assert.Equal(t, model.HookResponseEmpty, res.Response.Kind)
	case <-time.After(5 * time.Second):
		t.Fatal("对端断开后挂起的调用必须返回")
	}
	row := h.sessionRow(t, sess.ID)
	assert.Equal(t, model.ClaudeSessionStateIdle, row.State)
	assert.Nil(t, row.FollowupUntil)
	assert.NotNil(t, h.noticeRow(t).HoldEndedAt, "断开收尾即等待结束，提醒标为等待已结束")
	for _, r := range h.outboxRows(t) {
		assert.Equal(t, model.OutboxStatusCancelled, r.Status, "断开时取消待发通知")
	}
}

// TestWatchHoldUsesTokenPolicy 挂起时长来自 Token 策略，不再读用户的
// followup_seconds：把用户设置里的旧列改成 0 也照样挂起 15 秒。
func TestWatchHoldUsesTokenPolicy(t *testing.T) {
	h := startWith(t, func(cfg *servicesturns.Config, h *harness) {
		require.NoError(t, h.DB.Model(&model.UserSettings{}).
			Where("user_id = ?", h.UserID).
			Update("followup_seconds", 0).Error)
	})
	sess := registerSession(t, h, "sess-policy")
	in := h.stopInput(sess, nil)
	in.Policy.StopHoldSeconds = 15
	base := h.Clock.Now()

	done := h.stopAsync(in)
	require.Eventually(t, func() bool {
		return h.sessionRow(t, sess.ID).FollowupUntil != nil
	}, 2*time.Second, 5*time.Millisecond)
	open := h.sessionRow(t, sess.ID)
	require.NotNil(t, open.FollowupUntil)
	assert.True(t, open.FollowupUntil.Equal(base.Add(15*time.Second)),
		"挂起时长取 Token 策略的 15 秒，不取 followup_seconds=0")
	res := drainHold(t, h, done)
	assert.Equal(t, model.HookOutcomeHeld, res.Outcome)
}

// TestTurnsSettingsFallback 读不到用户设置按部署默认值兜底（宽限 15 秒）：
// 设置读取器置空时不失败，照常挂起并发提醒。
func TestTurnsSettingsFallback(t *testing.T) {
	h := startWith(t, func(cfg *servicesturns.Config, h *harness) {
		cfg.Settings = nil // turns 读不到设置；通知域仍读得到（不受影响）
	})
	sess := registerSession(t, h, "sess-fallback")
	base := h.Clock.Now()
	done := h.stopAsync(h.stopInput(sess, nil))
	require.Eventually(t, func() bool {
		return h.sessionRow(t, sess.ID).FollowupUntil != nil
	}, 2*time.Second, 5*time.Millisecond, "读不到设置时按部署默认值照常挂起")
	rows := h.outboxRows(t)
	require.NotEmpty(t, rows)
	assert.True(t, rows[0].NotBefore.Equal(base.Add(15*time.Second)),
		"宽限按部署默认值 15 秒")
	res := drainHold(t, h, done)
	assert.Equal(t, model.HookOutcomeHeld, res.Outcome)
}

// TestTurnsNoticeCreatedOnBus 挂起分支产生提醒时 notice.created 上总线：
// 先订阅再触发 Stop，事件先于挂起结束到达。
func TestTurnsNoticeCreatedOnBus(t *testing.T) {
	h := start(t)
	sess := registerSession(t, h, "sess-bus")
	sub := h.Bus.Subscribe(h.UserID)
	defer sub.Close()

	done := h.stopAsync(h.stopInput(sess, nil))
	select {
	case ev := <-sub.C:
		assert.Equal(t, realtime.EventNoticeCreated, ev.Type)
		assert.Equal(t, noticeIDOf(t, h), ev.RefID)
	case <-time.After(5 * time.Second):
		t.Fatal("notice.created 必须发布到总线")
	}
	res := drainHold(t, h, done)
	assert.Equal(t, model.HookOutcomeHeld, res.Outcome)
}

// noticeIDOf 取属主当前唯一提醒的 ID。
func noticeIDOf(t *testing.T, h *harness) string {
	t.Helper()
	return h.noticeRow(t).ID
}

// TestWatchHoldEndedFromInbox 用户在收件箱点“结束”（ADR-0011）：总线事件
// 唤醒挂起，回空回应让 Claude 停止本轮；提醒标等待已结束，待发通知取消。
func TestWatchHoldEndedFromInbox(t *testing.T) {
	h := start(t)
	sess := registerSession(t, h, "sess-end")
	done := h.stopAsync(h.stopInput(sess, nil))

	require.Eventually(t, func() bool {
		return h.sessionRow(t, sess.ID).FollowupUntil != nil
	}, 2*time.Second, 5*time.Millisecond, "值守挂起必须先开启")
	notice := h.noticeRow(t)
	require.Nil(t, notice.HoldEndedAt)

	h.Bus.Publish(h.UserID, realtime.Event{Type: realtime.EventStopHoldEnded, RefID: notice.ID})

	select {
	case res := <-done:
		assert.Equal(t, model.HookResponseEmpty, res.Response.Kind)
		assert.Equal(t, model.HookOutcomeHeld, res.Outcome)
	case <-time.After(2 * time.Second):
		t.Fatal("结束等待必须唤醒挂起")
	}
	row := h.sessionRow(t, sess.ID)
	assert.Equal(t, model.ClaudeSessionStateIdle, row.State)
	assert.Nil(t, row.FollowupUntil, "结束等待关窗")
	assert.NotNil(t, h.noticeRow(t).HoldEndedAt, "提醒标等待已结束")
	for _, r := range h.outboxRows(t) {
		assert.Equal(t, model.OutboxStatusCancelled, r.Status, "结束等待取消待发通知")
	}
}
