// 票 11 的 Stop 路径用例：ingest 编排 → turns 决策树 → 认领与续做。
// 回应逐字段验证，入口记录按分支记 held。
package ingest_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// submitStop 上报一次 Stop，返回回应原文与入口记录。
func (h *harness) submitStop(t *testing.T, sessionKey, raw string) (string, model.HookEvent) {
	t.Helper()
	resp, rec, err := h.Svc.Ingest(ctxIP(), h.report("stop", []byte(raw)))
	require.NoError(t, err)
	encoded, err := model.EncodeHookResponse(resp)
	require.NoError(t, err)
	return string(encoded), rec
}

// TestIngestStopDeliversQueuedInstruction 值守开启且队列有指令：带指令续做
// （via=turn_end），不开窗口、不发提醒，入口记录记 held，会话回 running。
func TestIngestStopDeliversQueuedInstruction(t *testing.T) {
	h := startFull(t)
	h.Token.WatchMode = true
	out, _ := h.submit(t, "sess-11") // 登记会话（在电脑前）
	require.Equal(t, "{}", out)

	row := h.enqueue(t, "sess-11", "把回归测试补上")
	out, rec := h.submitStop(t, "sess-11", `{"session_id":"sess-11","cwd":"/home/x/demo","stop_hook_active":false,"last_assistant_message":"第一轮完成","background_tasks":[],"session_crons":[]}`)
	assert.Contains(t, out, `"decision":"block"`)
	assert.Contains(t, out, "把回归测试补上", "reason 是固定说明加指令正文")
	assert.NotContains(t, out, "hookSpecificOutput", "带指令续做不带决策字段（ADR-0004）")

	got := h.deliveredInstruction(t, "sess-11")
	assert.Equal(t, row.ID, got.ID)
	assert.Equal(t, model.InstructionDeliveredViaTurnEnd, got.DeliveredVia)
	assert.Equal(t, rec.ID, got.DeliveredEventID, "delivered_event_id 记这次入口记录")
	assert.Equal(t, model.HookOutcomeHeld, rec.Outcome, "带指令续做的入口记录记 held")

	var sess model.ClaudeSession
	require.NoError(t, h.DB.Where("session_key = ?", "sess-11").First(&sess).Error)
	assert.Equal(t, model.ClaudeSessionStateRunning, sess.State, "续做后会话回 running")
	assert.Nil(t, sess.FollowupUntil, "不开追问窗口")
	var notices int64
	require.NoError(t, h.DB.Model(&model.Notice{}).Count(&notices).Error)
	assert.Equal(t, int64(0), notices, "不发提醒")
}

// TestIngestStopWatchOffContinuesOnStopInstruction ADR-0008：值守关闭时，
// 带"下一轮结束"时机的指令也会让这次 Stop 立即续做（回 block，不挂起、
// 不发通知）。
func TestIngestStopWatchOffContinuesOnStopInstruction(t *testing.T) {
	h := startFull(t)
	out, _ := h.submit(t, "sess-off-continue")
	require.Equal(t, "{}", out)

	row := h.enqueue(t, "sess-off-continue", "接着跑回归")
	out, rec := h.submitStop(t, "sess-off-continue", `{"session_id":"sess-off-continue","cwd":"/home/x/demo","stop_hook_active":false,"last_assistant_message":"第一轮完成","background_tasks":[],"session_crons":[]}`)
	assert.Contains(t, out, `"decision":"block"`, "带指令续做")
	assert.Equal(t, model.HookOutcomeHeld, rec.Outcome)

	var got model.Instruction
	require.NoError(t, h.DB.Where("id = ?", row.ID).First(&got).Error)
	assert.Equal(t, model.InstructionStatusDelivered, got.Status)
	assert.Equal(t, model.InstructionDeliveredViaTurnEnd, got.DeliveredVia)
}

// TestIngestStopWatchOffKeepsPromptOnlyInstruction 只接受"下次提交提示词"
// 的指令不在一轮结束时被带走：回 {}、会话 idle，指令留在队列。
func TestIngestStopWatchOffKeepsPromptOnlyInstruction(t *testing.T) {
	h := startFull(t) // Token 默认值守关闭
	out, _ := h.submit(t, "sess-off-queue")
	require.Equal(t, "{}", out)

	row := h.enqueuePromptOnly(t, "sess-off-queue", "等下一次提示词再送")
	out, rec := h.submitStop(t, "sess-off-queue", `{"session_id":"sess-off-queue","cwd":"/home/x/demo","stop_hook_active":false,"last_assistant_message":"第一轮完成","background_tasks":[],"session_crons":[]}`)
	assert.Equal(t, "{}", out, "值守关闭不认领队列")
	assert.Equal(t, model.HookOutcomePassed, rec.Outcome)

	var got model.Instruction
	require.NoError(t, h.DB.Where("id = ?", row.ID).First(&got).Error)
	assert.Equal(t, model.InstructionStatusQueued, got.Status, "指令留在队列")
	assert.Empty(t, got.DeliveredVia)

	var sess model.ClaudeSession
	require.NoError(t, h.DB.Where("session_key = ?", "sess-off-queue").First(&sess).Error)
	assert.Equal(t, model.ClaudeSessionStateIdle, sess.State)
}

// TestIngestStopHookActivePassesThrough 续做后的结束（stop_hook_active
// 为真）：队列空时直接放行，不开窗口不发提醒；入口记录记 passed。
func TestIngestStopHookActivePassesThrough(t *testing.T) {
	h := startFull(t)
	out, _ := h.submit(t, "sess-13") // 登记会话（在电脑前：presence 兜底也放行）
	require.Equal(t, "{}", out)

	out, rec := h.submitStop(t, "sess-13", `{"session_id":"sess-13","cwd":"/home/x/demo","stop_hook_active":true,"last_assistant_message":"续做完成","background_tasks":[],"session_crons":[]}`)
	assert.Equal(t, "{}", out)
	assert.Equal(t, model.HookOutcomePassed, rec.Outcome)

	var sess model.ClaudeSession
	require.NoError(t, h.DB.Where("session_key = ?", "sess-13").First(&sess).Error)
	assert.Equal(t, model.ClaudeSessionStateIdle, sess.State)
	assert.Nil(t, sess.FollowupUntil)
	var notices int64
	require.NoError(t, h.DB.Model(&model.Notice{}).Count(&notices).Error)
	assert.Equal(t, int64(0), notices)
}

// TestIngestStopDegraded 编排不可用（turns 为 nil）：登记会话后立即回空
// 回应，失败即退回（与票 06 的放行行为一致）。
func TestIngestStopDegraded(t *testing.T) {
	h := start(t)
	resp, rec, err := h.Svc.Ingest(ctxIP(), h.report("stop", []byte(`{"session_id":"s1","cwd":"/x/y","stop_hook_active":false,"last_assistant_message":"完成","background_tasks":[]}`)))
	require.NoError(t, err)
	encoded, err := model.EncodeHookResponse(resp)
	require.NoError(t, err)
	assert.Equal(t, "{}", string(encoded))
	assert.Equal(t, model.HookOutcomePassed, rec.Outcome)

	var sess model.ClaudeSession
	require.NoError(t, h.DB.Where("session_key = ?", "s1").First(&sess).Error)
	assert.Equal(t, model.ClaudeSessionStateIdle, sess.State)
}

// stopCall 是一次后台 Stop 上报的结果。
type stopCall struct {
	body string
	rec  model.HookEvent
	err  error
}

// startStopCall 在后台发起一次 Stop（值守开启时会挂起）。
func startStopCall(h *harness, ctx context.Context) <-chan stopCall {
	done := make(chan stopCall, 1)
	go func() {
		resp, rec, err := h.Svc.Ingest(ctx, h.report("stop", []byte(
			`{"session_id":"watch-sess","cwd":"/x/demo","stop_hook_active":false,`+
				`"last_assistant_message":"第一轮完成","background_tasks":[],"session_crons":[]}`)))
		if err != nil {
			done <- stopCall{err: err}
			return
		}
		raw, _ := model.EncodeHookResponse(resp)
		done <- stopCall{body: string(raw), rec: rec}
	}()
	return done
}

// waitStop 等待后台 Stop 返回；advance 为真时按小步推进假时钟（避免计时器
// 注册晚于断言的竞态）。超过 10 秒墙钟判失败。
func waitStop(t *testing.T, h *harness, done <-chan stopCall, advance bool) stopCall {
	t.Helper()
	const step = 500 * time.Millisecond
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case res := <-done:
			return res
		default:
		}
		if advance {
			h.Clock.Advance(step)
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("Stop 调用在预期时间内没有返回")
	return stopCall{}
}

// waitNotice 等到属主出现一条提醒。
func waitNotice(t *testing.T, h *harness) model.Notice {
	t.Helper()
	var row model.Notice
	require.Eventually(t, func() bool {
		return h.DB.Where("user_id = ?", h.Token.UserID).First(&row).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "值守开启时必须创建提醒")
	return row
}

// outboxRows 取属主的全部出站行。
func outboxRows(t *testing.T, h *harness) []model.NotificationOutbox {
	t.Helper()
	var rows []model.NotificationOutbox
	require.NoError(t, h.DB.Where("user_id = ?", h.Token.UserID).Find(&rows).Error)
	return rows
}

// TestStopWatchOffPassesFast 值守关闭：立即回 {}，不建提醒、不发通知；
// 会话与入口记录照常保留。
func TestStopWatchOffPassesFast(t *testing.T) {
	h := startFull(t) // Token 默认值守关闭
	h.Token.StopHoldSeconds = 60

	out, rec := h.submitStop(t, "watch-off", `{"session_id":"watch-off","cwd":"/x/demo","stop_hook_active":false,"last_assistant_message":"完成","background_tasks":[]}`)
	assert.Equal(t, "{}", out)
	assert.Equal(t, model.HookOutcomePassed, rec.Outcome)

	var notices int64
	require.NoError(t, h.DB.Model(&model.Notice{}).Count(&notices).Error)
	assert.Equal(t, int64(0), notices, "值守关闭不建提醒")
	assert.Empty(t, outboxRows(t, h), "值守关闭不发通知")

	var sess model.ClaudeSession
	require.NoError(t, h.DB.Where("session_key = ?", "watch-off").First(&sess).Error)
	assert.Equal(t, model.ClaudeSessionStateIdle, sess.State)
}

// TestStopWatchOnTimeout 值守开启：创建提醒、按宽限入队通知并挂起；
// 挂起到点回 {}，提醒标为“等待已结束”，会话落回 idle。
func TestStopWatchOnTimeout(t *testing.T) {
	h := startFull(t)
	h.Token.WatchMode = true
	h.Token.StopHoldSeconds = 60
	base := h.Clock.Now()

	done := startStopCall(h, ctxIP())
	notice := waitNotice(t, h)

	rows := outboxRows(t, h)
	require.NotEmpty(t, rows, "值守开启必须入队通知")
	for _, row := range rows {
		assert.Equal(t, model.OutboxKindNoticeFinished, row.Kind)
		assert.True(t, row.NotBefore.Equal(base.Add(15*time.Second)),
			"通知在宽限 15 秒后发出")
	}

	res := waitStop(t, h, done, true)
	require.NoError(t, res.err)
	assert.Equal(t, "{}", res.body, "挂起到点回空回应")
	assert.Equal(t, model.HookOutcomeHeld, res.rec.Outcome)

	var got model.Notice
	require.NoError(t, h.DB.Where("id = ?", notice.ID).First(&got).Error)
	require.NotNil(t, got.HoldEndedAt, "挂起到点后提醒标为等待已结束")

	var sess model.ClaudeSession
	require.NoError(t, h.DB.Where("session_key = ?", "watch-sess").First(&sess).Error)
	assert.Equal(t, model.ClaudeSessionStateIdle, sess.State)
	assert.Nil(t, sess.FollowupUntil)
}

// TestStopWatchOnInstructionContinues 挂起期间指令到达：认领（via=followup）、
// 取消待发通知、回 block 续做，提醒不标等待已结束。
func TestStopWatchOnInstructionContinues(t *testing.T) {
	h := startFull(t)
	h.Token.WatchMode = true
	h.Token.StopHoldSeconds = 60

	done := startStopCall(h, ctxIP())
	notice := waitNotice(t, h)

	var sess model.ClaudeSession
	require.NoError(t, h.DB.Where("session_key = ?", "watch-sess").First(&sess).Error)
	inst, err := h.Instructions.CreateWithDelivery(context.Background(), h.Token.UserID, sess.ID,
		"把测试补完再停", model.InstructionViaWeb, true, false)
	require.NoError(t, err)

	res := waitStop(t, h, done, false)
	require.NoError(t, res.err)
	assert.Contains(t, res.body, `"decision":"block"`)
	assert.Contains(t, res.body, "把测试补完再停", "reason 是固定说明加指令正文")
	assert.Equal(t, model.HookOutcomeHeld, res.rec.Outcome)

	var got model.Instruction
	require.NoError(t, h.DB.Where("id = ?", inst.ID).First(&got).Error)
	assert.Equal(t, model.InstructionStatusDelivered, got.Status)
	assert.Equal(t, model.InstructionDeliveredViaFollowup, got.DeliveredVia)
	assert.Equal(t, res.rec.ID, got.DeliveredEventID)

	var after model.Notice
	require.NoError(t, h.DB.Where("id = ?", notice.ID).First(&after).Error)
	assert.NotNil(t, after.HoldEndedAt, "指令续做即等待结束，提醒标为等待已结束")
	for _, row := range outboxRows(t, h) {
		assert.Equal(t, model.OutboxStatusCancelled, row.Status, "指令续做时取消待发通知")
	}
}

// TestStopWatchOnDisconnect 对端断开：挂起结束、回空、取消待发通知，
// 提醒不标等待已结束。
func TestStopWatchOnDisconnect(t *testing.T) {
	h := startFull(t)
	h.Token.WatchMode = true
	h.Token.StopHoldSeconds = 60

	ctx, cancel := context.WithCancel(ctxIP())
	done := startStopCall(h, ctx)
	notice := waitNotice(t, h)
	cancel()

	res := waitStop(t, h, done, false)
	require.NoError(t, res.err)
	assert.Equal(t, "{}", res.body)

	var after model.Notice
	require.NoError(t, h.DB.Where("id = ?", notice.ID).First(&after).Error)
	assert.NotNil(t, after.HoldEndedAt, "断开收尾即等待结束，提醒标为等待已结束")
	for _, row := range outboxRows(t, h) {
		assert.Equal(t, model.OutboxStatusCancelled, row.Status, "断开时取消待发通知")
	}
}

// TestStopWatchHoldShorterThanGrace 挂起时长小于宽限：通知等到挂起结束
// 再入队（not_before = 挂起结束），避免还能续做时打扰用户。
func TestStopWatchHoldShorterThanGrace(t *testing.T) {
	h := startFull(t)
	h.Token.WatchMode = true
	h.Token.StopHoldSeconds = 15
	require.NoError(t, h.DB.Model(&model.UserSettings{}).
		Where("user_id = ?", h.Token.UserID).Update("grace_seconds", 30).Error)
	base := h.Clock.Now()

	done := startStopCall(h, ctxIP())
	waitNotice(t, h)

	rows := outboxRows(t, h)
	require.NotEmpty(t, rows)
	for _, row := range rows {
		assert.True(t, row.NotBefore.Equal(base.Add(15*time.Second)),
			"挂起短于宽限时通知在挂起结束时刻发出")
	}
	res := waitStop(t, h, done, true)
	require.NoError(t, res.err)
	assert.Equal(t, "{}", res.body)
}
