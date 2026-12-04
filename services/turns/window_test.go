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

// awaySession 登记一个不在电脑前的会话（10 分钟前提交过提示词）。
func awaySession(t *testing.T, h *harness, key string) model.ClaudeSession {
	t.Helper()
	at := h.Clock.Now().Add(-600 * time.Second)
	return h.register(t, key, &at)
}

// TestFollowupWindowInstructionArrives 窗口内提交指令：Stop 回应 block
// 加固定说明加正文，指令 claimed via=followup、关窗、会话回 running；
// 续做后的那次结束（stop_hook_active 为真）不再开窗口（验收清单第 2、3 条）。
func TestFollowupWindowInstructionArrives(t *testing.T) {
	h := start(t)
	sess := awaySession(t, h, "sess-win")
	in := h.stopInput(sess, nil)
	done := h.stopAsync(in)

	// 窗口开出来后，用户从另一个入口提交指令（Create 的正常业务路径）。
	require.Eventually(t, func() bool {
		return h.sessionRow(t, sess.ID).FollowupUntil != nil
	}, 2*time.Second, 5*time.Millisecond, "追问窗口必须先开启")
	inst := h.enqueue(t, sess.ID, "把测试补完再停")

	res, ok := <-done
	require.True(t, ok, "窗口内到达的指令必须唤醒挂起的调用")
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

	// 关窗、会话回 running。
	row := h.sessionRow(t, sess.ID)
	assert.Equal(t, model.ClaudeSessionStateRunning, row.State)
	assert.Nil(t, row.FollowupUntil, "指令到达即关窗")

	// 续做后的结束：不再开窗口、不发提醒；队列空回空回应。
	h.Clock.Advance(time.Minute)
	next := h.stopInput(sess, func(p *model.StopPayload) { p.StopHookActive = true })
	nextRes := h.stop(t, next)
	assert.Equal(t, model.HookResponseEmpty, nextRes.Response.Kind)
	assert.Equal(t, model.HookOutcomePassed, nextRes.Outcome)
	row = h.sessionRow(t, sess.ID)
	assert.Equal(t, model.ClaudeSessionStateIdle, row.State)
	assert.Nil(t, row.FollowupUntil, "续做后的结束不再开窗口")
	var notices int64
	require.NoError(t, h.DB.Model(&model.Notice{}).Count(&notices).Error)
	assert.Equal(t, int64(1), notices, "不发第二条提醒")
}

// TestFollowupWindowWrongSessionWakeup 别的会话的指令到达（误唤醒）：
// 继续等，窗口到点回空回应。
func TestFollowupWindowWrongSessionWakeup(t *testing.T) {
	h := start(t)
	sess := awaySession(t, h, "sess-a")
	other := awaySession(t, h, "sess-b")
	done := h.stopAsync(h.stopInput(sess, nil))
	require.Eventually(t, func() bool {
		return h.sessionRow(t, sess.ID).FollowupUntil != nil
	}, 2*time.Second, 5*time.Millisecond)

	// 别的会话来一条指令：唤醒但认领不到（认领按会话过滤）。
	h.enqueue(t, other.ID, "这是别的会话的指令")
	res := drainHold(t, h, done)
	assert.Equal(t, model.HookResponseEmpty, res.Response.Kind)
	assert.Equal(t, 1, int(h.queuedCount(t, other.ID)), "别的会话的指令不受影响")
}

// TestFollowupWindowCtxCancel 对端断开（Claude Code 超时或退出）：窗口
// 随之结束，回空回应，会话落回 idle，followup_until 清空。
func TestFollowupWindowCtxCancel(t *testing.T) {
	h := start(t)
	sess := awaySession(t, h, "sess-cancel")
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
}

// TestFollowupZeroSeconds 用户把 followup_seconds 配成 0：创建提醒但不
// 挂起，直接放行（§6 取值范围 0 到 300 的边界）。
func TestFollowupZeroSeconds(t *testing.T) {
	h := startWith(t, func(cfg *servicesturns.Config, h *harness) {
		require.NoError(t, h.DB.Model(&model.UserSettings{}).
			Where("user_id = ?", h.UserID).
			Update("followup_seconds", 0).Error)
	})
	sess := awaySession(t, h, "sess-zero")
	res := h.stop(t, h.stopInput(sess, nil))
	assert.Equal(t, model.HookResponseEmpty, res.Response.Kind)
	assert.Equal(t, model.HookOutcomePassed, res.Outcome)
	notice := h.noticeRow(t)
	assert.Equal(t, "第一轮完成", string(notice.Body), "提醒仍然创建")
	row := h.sessionRow(t, sess.ID)
	assert.Equal(t, model.ClaudeSessionStateIdle, row.State)
	assert.Nil(t, row.FollowupUntil, "零窗口不开窗")
}

// TestTurnsNoticeCreatedOnBus 窗口分支产生提醒时 notice.created 上总线：
// 先订阅再触发 Stop，事件先于窗口结束到达（验收清单第 1 条的事件一半）。
func TestTurnsNoticeCreatedOnBus(t *testing.T) {
	h := start(t)
	sess := awaySession(t, h, "sess-bus")
	sub := h.Bus.Subscribe(h.UserID)
	defer sub.Close()

	done := h.stopAsync(h.stopInput(sess, nil))
	select {
	case ev := <-sub.C:
		assert.Equal(t, realtime.EventNoticeCreated, ev.Type)
		assert.Equal(t, noticeIDOf(t, h), ev.RefID)
	case <-time.After(2 * time.Second):
		t.Fatal("notice.created 必须发布到总线")
	}
	res := drainHold(t, h, done)
	assert.Equal(t, model.HookOutcomeHeld, res.Outcome)
}

// TestTurnsSettingsFallback 读不到设置按部署默认值兜底（presence 300、
// followup 60）：设置行为空时不失败、照常开窗。
func TestTurnsSettingsFallback(t *testing.T) {
	h := startWith(t, func(cfg *servicesturns.Config, h *harness) {
		// 删掉设置行：GetSettingsByUserID 返回 ErrNotFound。
		require.NoError(t, h.DB.Where("user_id = ?", h.UserID).Delete(&model.UserSettings{}).Error)
	})
	sess := awaySession(t, h, "sess-fallback")
	done := h.stopAsync(h.stopInput(sess, nil))
	require.Eventually(t, func() bool {
		return h.sessionRow(t, sess.ID).FollowupUntil != nil
	}, 2*time.Second, 5*time.Millisecond, "读不到设置时按部署默认值照常开窗")
	res := drainHold(t, h, done)
	assert.Equal(t, model.HookOutcomeHeld, res.Outcome)
}

// noticeIDOf 取属主当前唯一提醒的 ID。
func noticeIDOf(t *testing.T, h *harness) string {
	t.Helper()
	return h.noticeRow(t).ID
}
