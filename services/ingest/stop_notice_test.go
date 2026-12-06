// 值守 Stop 的新验收：每一次被处理的 Stop 都要提醒，且挂起期间时间线
// 必须已经能看到这次 Stop。这些用例描述目标行为，当前实现尚未满足，
// 属于先行的失败用例（不要为了“跑绿”改生产代码）。
package ingest_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// enableWatch 打开 Token 值守：先把策略落库，再更新内存里的 Token 值
// （h.report 用的是值拷贝，两者都要动）。
func enableWatch(t *testing.T, h *harness) {
	t.Helper()
	require.NoError(t, h.DB.Model(&model.APIToken{}).
		Where("id = ?", h.Token.ID).Update("watch_mode", true).Error)
	h.Token.WatchMode = true
}

// sessionIDFor 按 session_key 取会话行 ID：入口记录与提醒都按会话 ID 关联。
func sessionIDFor(t *testing.T, h *harness, sessionKey string) string {
	t.Helper()
	var sess model.ClaudeSession
	require.NoError(t, h.DB.Where("session_key = ?", sessionKey).First(&sess).Error)
	return sess.ID
}

// hasTurnFinishedNotice 报告该会话是否已有 turn_finished 提醒。
func hasTurnFinishedNotice(h *harness, sessionID string) bool {
	var count int64
	if err := h.DB.Model(&model.Notice{}).
		Where("claude_session_id = ? AND kind = ?", sessionID, model.NoticeKindTurnFinished).
		Count(&count).Error; err != nil {
		return false
	}
	return count > 0
}

// hasStopHookEvent 报告该会话是否已有 Stop 入口记录（时间线可见）。
func hasStopHookEvent(h *harness, sessionID string) bool {
	var count int64
	if err := h.DB.Model(&model.HookEvent{}).
		Where("claude_session_id = ? AND event = ?", sessionID, model.HookEventStop).
		Count(&count).Error; err != nil {
		return false
	}
	return count > 0
}

// waitDuringHold 在挂起期间用真实时间轮询条件（假时钟不会自己走），最多
// 2 秒；返回条件是否成立。用 assert 方式消费结果：即使条件不成立也要继续
// 推进假时钟收尾，避免后台调用永久挂起。
func waitDuringHold(cond func() bool) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

// startStopFor 在后台发起一次指定会话的 Stop，结果经通道返回（不调用
// require：它在测试 goroutine 之外运行）。
func startStopFor(h *harness, sessionKey, raw string) <-chan stopCall {
	done := make(chan stopCall, 1)
	go func() {
		resp, rec, err := h.Svc.Ingest(ctxIP(), h.report("stop", []byte(raw)))
		if err != nil {
			done <- stopCall{err: err}
			return
		}
		encoded, encErr := model.EncodeHookResponse(resp)
		if encErr != nil {
			done <- stopCall{err: encErr}
			return
		}
		done <- stopCall{body: string(encoded), rec: rec}
	}()
	return done
}

// advanceHoldToFinish 小步推进假时钟直到后台 Stop 返回：一旦结果到达立即
// 停止，保证挂起确实结束、总推进不少于挂起时长（可能因计时器注册晚于
// 首次推进而略多于 60 秒，延迟断言按 >= 处理）。
func advanceHoldToFinish(t *testing.T, h *harness, done <-chan stopCall) stopCall {
	t.Helper()
	const (
		step     = time.Second
		maxSteps = 120
	)
	for i := 0; i < maxSteps; i++ {
		select {
		case res := <-done:
			return res
		default:
		}
		h.Clock.Advance(step)
		time.Sleep(2 * time.Millisecond)
	}
	select {
	case res := <-done:
		return res
	case <-time.After(5 * time.Second):
		t.Fatal("Stop 调用在推进假时钟后仍未返回")
		return stopCall{}
	}
}

// TestStopHeldNoticeAndTimelineVisibleDuringHold 值守开启且队列空：挂起期间
// 必须已经能看到这次 Stop 的时间线（hook_events 有行）与 turn_finished
// 提醒；挂起到点回 {}，入口记录记 held，延迟不少于挂起时长。
func TestStopHeldNoticeAndTimelineVisibleDuringHold(t *testing.T) {
	h := startFull(t)
	enableWatch(t, h)
	h.Token.StopHoldSeconds = 60
	out, _ := h.submit(t, "sess-held")
	require.Equal(t, "{}", out)
	sessionID := sessionIDFor(t, h, "sess-held")

	done := startStopFor(h, "sess-held",
		`{"session_id":"sess-held","cwd":"/x/demo","stop_hook_active":false,`+
			`"last_assistant_message":"第一轮完成","background_tasks":[],"session_crons":[]}`)

	// 挂起期间：提醒先落库，随后（目标行为）时间线也应已可见。
	assert.True(t, waitDuringHold(func() bool { return hasTurnFinishedNotice(h, sessionID) }),
		"挂起期间必须已经创建 turn_finished 提醒")
	assert.True(t, waitDuringHold(func() bool { return hasStopHookEvent(h, sessionID) }),
		"挂起期间 hook_events 必须已有这次 Stop 的记录（时间线可见）")

	res := advanceHoldToFinish(t, h, done)
	require.NoError(t, res.err)
	assert.Equal(t, "{}", res.body, "挂起到点回空回应")
	assert.Equal(t, model.HookOutcomeHeld, res.rec.Outcome, "值守挂起记 held")
	assert.GreaterOrEqual(t, res.rec.LatencyMs, 60000, "延迟覆盖整个挂起时长")
}

// TestStopWithQueuedInstructionRepliesWithoutNotice 值守开启且队列里有
// on_stop 指令：立即回 block 续做（via=turn_end），不挂起、不建提醒。
func TestStopWithQueuedInstructionRepliesWithoutNotice(t *testing.T) {
	h := startFull(t)
	enableWatch(t, h)
	out, _ := h.submit(t, "sess-stop-inst")
	require.Equal(t, "{}", out)
	sessionID := sessionIDFor(t, h, "sess-stop-inst")

	row := h.enqueue(t, "sess-stop-inst", "把回归测试补上")
	out, _ = h.submitStop(t, "sess-stop-inst",
		`{"session_id":"sess-stop-inst","cwd":"/x/demo","stop_hook_active":false,`+
			`"last_assistant_message":"第一轮完成","background_tasks":[],"session_crons":[]}`)
	assert.Contains(t, out, `"decision":"block"`, "队列有 on_stop 指令时立即续做")

	got := h.deliveredInstruction(t, "sess-stop-inst")
	assert.Equal(t, row.ID, got.ID)
	assert.Equal(t, model.InstructionStatusDelivered, got.Status)
	assert.Equal(t, model.InstructionDeliveredViaTurnEnd, got.DeliveredVia, "经 turn_end 送达")

	assert.False(t, hasTurnFinishedNotice(h, sessionID), "带指令续做不建提醒")
}

// TestStopAfterContinuationStillNotifies 续做结束（stop_hook_active 为真）
// 不再被特殊放行：队列空时仍要挂起并提醒，且挂起期间时间线已可见。
func TestStopAfterContinuationStillNotifies(t *testing.T) {
	h := startFull(t)
	enableWatch(t, h)
	h.Token.StopHoldSeconds = 60
	out, _ := h.submit(t, "sess-cont")
	require.Equal(t, "{}", out)
	sessionID := sessionIDFor(t, h, "sess-cont")

	done := startStopFor(h, "sess-cont",
		`{"session_id":"sess-cont","cwd":"/x/demo","stop_hook_active":true,`+
			`"last_assistant_message":"续做完成","background_tasks":[],"session_crons":[]}`)

	// stop_hook_active 不再抑制提醒与挂起。
	assert.True(t, waitDuringHold(func() bool { return hasTurnFinishedNotice(h, sessionID) }),
		"续做结束也必须创建 turn_finished 提醒")
	assert.True(t, waitDuringHold(func() bool { return hasStopHookEvent(h, sessionID) }),
		"挂起期间 hook_events 必须已有这次 Stop 的记录（时间线可见）")

	res := advanceHoldToFinish(t, h, done)
	require.NoError(t, res.err)
	assert.Equal(t, "{}", res.body, "挂起到点回空回应")
	assert.Equal(t, model.HookOutcomeHeld, res.rec.Outcome, "续做后的结束也要挂起并记 held")
}
