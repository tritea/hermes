// 票 11 的 Stop 路径用例：ingest 编排 → turns 决策树 → 认领与续做。
// 回应逐字段验证，入口记录按分支记 held。
package ingest_test

import (
	"testing"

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

// TestIngestStopDeliversQueuedInstruction 队列有指令：带指令续做
// （via=turn_end），不开窗口、不发提醒，入口记录记 held，会话回 running。
func TestIngestStopDeliversQueuedInstruction(t *testing.T) {
	h := startFull(t)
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
