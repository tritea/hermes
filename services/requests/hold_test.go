package requests_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	servicesrequests "git.podcode.net/podcode/hermes/services/requests"
)

// TestHoldDecideAllow hold → 决策 allow → 回应 `{"decision":{"behavior":"allow"}}`
// 写回挂起的调用（票 07 验收清单第 1 条全链路的服务层一半）。
func TestHoldDecideAllow(t *testing.T) {
	h := start(t)
	done, _ := h.awaitInBackground("sess-1")
	req := h.waitForPending(t, "sess-1")

	decided, err := h.Svc.ApplyDecision(context.Background(), h.UserID, req.ID,
		model.DecisionInput{Type: model.DecisionTypeAllow}, model.DecisionViaWeb)
	require.NoError(t, err)
	assert.Equal(t, model.RequestStatusApproved, decided.Status)

	res := <-done
	require.NoError(t, err)
	assert.Equal(t, model.HookOutcomeHeld, res.Outcome)
	assert.Equal(t, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}`, requireAllow(t, res))

	var row model.Request
	require.NoError(t, h.DB.Where("id = ?", req.ID).First(&row).Error)
	assert.Equal(t, model.RequestStatusApproved, row.Status)
	assert.Equal(t, model.ResponseStatusSent, row.ResponseStatus, "回应如实记 sent")
	require.NotNil(t, row.RespondedAt)
	assert.Equal(t, model.DecisionViaWeb, row.DecisionVia)
}

// TestHoldDecideDenyShapes deny 带附言 / deny 加 interrupt / handback 三种
// 决策的回应形态与 api.md 第 4 节一致（票 07 验收清单第 2 条）。
func TestHoldDecideDenyShapes(t *testing.T) {
	cases := []struct {
		name string
		in   model.DecisionInput
		body string
	}{
		{"deny带附言", model.DecisionInput{Type: model.DecisionTypeDeny, Message: strPtr2("换个思路")},
			`{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"换个思路"}}}`},
		{"deny加interrupt", model.DecisionInput{Type: model.DecisionTypeDeny, Interrupt: true},
			`{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","interrupt":true}}}`},
		{"handback", model.DecisionInput{Type: model.DecisionTypeHandback},
			`{}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := start(t)
			done, _ := h.awaitInBackground("sess-1")
			req := h.waitForPending(t, "sess-1")
			_, err := h.Svc.ApplyDecision(context.Background(), h.UserID, req.ID, tc.in, model.DecisionViaWeb)
			require.NoError(t, err)
			res := <-done
			assert.Equal(t, tc.body, requireAllow(t, res))
		})
	}
}

// TestHoldExpiryNoDeny 等待窗口结束回 {}，请求 expired（票 07 验收清单第 3 条，
// 注入时钟，不真的等）。
func TestHoldExpiryNoDeny(t *testing.T) {
	h := start(t)
	done, _ := h.awaitInBackground("sess-1")
	req := h.waitForPending(t, "sess-1")
	require.NotNil(t, req.GraceUntil)
	require.NotNil(t, req.WaitUntil)
	assert.True(t, req.WaitUntil.Equal(h.Clock.Now().Add(300*time.Second)), "wait_until 是当前时间加等待窗口")

	h.Clock.Advance(300 * time.Second)
	res := <-done
	assert.Equal(t, `{}`, requireAllow(t, res))
	assert.Equal(t, model.HookOutcomeHeld, res.Outcome)

	var row model.Request
	require.NoError(t, h.DB.Where("id = ?", req.ID).First(&row).Error)
	assert.Equal(t, model.RequestStatusExpired, row.Status)
	assert.Equal(t, model.ResponseStatusSent, row.ResponseStatus, "空回应也写出了")
	assert.Equal(t, "", row.DecisionType, "expired 没有决策")
}

// TestHoldExpiryDenyOnTimeout 开启超时拒绝：回 deny 带预设附言（票 07
// 验收清单第 3 条后半）。
func TestHoldExpiryDenyOnTimeout(t *testing.T) {
	h := start(t)
	var st model.UserSettings
	require.NoError(t, h.DB.Where("user_id = ?", h.UserID).First(&st).Error)
	require.NoError(t, h.DB.Model(&st).Updates(map[string]any{
		"deny_on_timeout": true, "deny_message": "不在电脑前，先拒绝"}).Error)

	done, _ := h.awaitInBackground("sess-1")
	req := h.waitForPending(t, "sess-1")
	h.Clock.Advance(300 * time.Second)
	res := <-done
	assert.JSONEq(t, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"不在电脑前，先拒绝"}}}`, requireAllow(t, res))

	// 加密列经仓储读回（票 15）：直接查库的 decision_message 是密文。
	row, err := h.Store.GetRequestByID(context.Background(), h.UserID, req.ID)
	require.NoError(t, err)
	assert.Equal(t, model.RequestStatusDeniedTimeout, row.Status)
	assert.Equal(t, model.DecisionTypeDeny, row.DecisionType)
	assert.Equal(t, model.DecisionViaSystem, row.DecisionVia)
	assert.Equal(t, "不在电脑前，先拒绝", string(row.DecisionMessage))
}

// TestHoldCtxCancel 对端断开（context 取消）记 client_gone，绝不记已应用，
// 回应形态仍是空回应（票 07 验收清单第 5 条）。
func TestHoldCtxCancel(t *testing.T) {
	h := start(t)
	done, cancel := h.awaitInBackground("sess-1")
	req := h.waitForPending(t, "sess-1")
	cancel()
	res := <-done
	assert.Equal(t, `{}`, requireAllow(t, res))

	var row model.Request
	require.NoError(t, h.DB.Where("id = ?", req.ID).First(&row).Error)
	assert.Equal(t, model.RequestStatusClientGone, row.Status)
	assert.Equal(t, model.ResponseStatusClientGone, row.ResponseStatus, "对端断开绝不记已应用")
	assert.Equal(t, "", row.DecisionType)
}

// TestHoldDecisionRaceBeforeCreate 决策先落库、断开后到：断开路径的
// 转换输了，尊重赢家的决策状态，回应仍是决策形态（status approved，
// response_status client_gone——写回没有意义但状态如实）。
func TestHoldDecisionRaceBeforeDisconnect(t *testing.T) {
	h := start(t)
	done, cancel := h.awaitInBackground("sess-1")
	req := h.waitForPending(t, "sess-1")
	_, err := h.Svc.ApplyDecision(context.Background(), h.UserID, req.ID,
		model.DecisionInput{Type: model.DecisionTypeAllow}, model.DecisionViaWeb)
	require.NoError(t, err)
	// 票 16 起 ApplyDecision 按 read-after-patch 等持有调用的收尾落完
	// response_status 才返回：返回时回应已经写给了还连着的对端，之后
	// 的 cancel 只影响回应能否写上连接，行上的回应状态不变（旧用例钉的
	// 是“决策返回与收尾补写之间”的竞态窗口，排序修复后该窗口不再存在）。
	cancel()
	res := <-done
	assert.Contains(t, requireAllow(t, res), `"behavior":"allow"`)
	var row model.Request
	require.NoError(t, h.DB.Where("id = ?", req.ID).First(&row).Error)
	assert.Equal(t, model.RequestStatusApproved, row.Status)
	assert.Equal(t, model.ResponseStatusSent, row.ResponseStatus, "决策返回时收尾已按对端在线补写 sent")
}

// TestNextIngestMarksClientGone 本地先处理判定：挂起期间同会话下一个
// 入口事件到达，旧请求转 client_gone，挂起的调用拿到 {}（票 07 验收
// 清单第 4 条，spike FINDINGS S1）。
func TestNextIngestMarksClientGone(t *testing.T) {
	h := start(t)
	done, _ := h.awaitInBackground("sess-1")
	req := h.waitForPending(t, "sess-1")

	// 同会话的下一次入口事件（ingest 侧调用）。
	h.Svc.ExpireForLocalActivity(context.Background(), h.UserID, "sess-1")
	res := <-done
	assert.Equal(t, `{}`, requireAllow(t, res), "本地先处理时挂起的调用回空回应")

	var row model.Request
	require.NoError(t, h.DB.Where("id = ?", req.ID).First(&row).Error)
	assert.Equal(t, model.RequestStatusClientGone, row.Status)
	assert.Equal(t, model.ResponseStatusSent, row.ResponseStatus, "调用还连着，{} 写出了")

	// 迟到的决策被拒。
	_, err := h.Svc.ApplyDecision(context.Background(), h.UserID, req.ID,
		model.DecisionInput{Type: model.DecisionTypeAllow}, model.DecisionViaWeb)
	require.ErrorIs(t, err, servicesrequests.ErrRequestNotPending)
}

// TestHoldAnsweredQuestion 提问得到答案：回应带原始正文另加 answers
// （api.md 第 4 节的 answered 形态）。
func TestHoldAnsweredQuestion(t *testing.T) {
	h := start(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan servicesrequests.AwaitResult, 1)
	go func() {
		in := h.awaitInput("sess-1")
		in.Payload.ToolName = "AskUserQuestion"
		in.Payload.ToolInput = []byte(`{"questions":[{"question":"用哪个端口?","options":[{"label":"8080"},{"label":"3000"}],"multiSelect":false}]}`)
		res, err := h.Svc.AwaitPermission(ctx, in)
		if err == nil {
			done <- res
		}
	}()
	defer cancel()

	var row model.Request
	require.Eventually(t, func() bool {
		return h.DB.Where("claude_session_id = ? AND status = ?", "sess-1", model.RequestStatusPending).
			First(&row).Error == nil
	}, 2*time.Second, 5*time.Millisecond)
	_, err := h.Svc.ApplyDecision(context.Background(), h.UserID, row.ID,
		model.DecisionInput{Type: model.DecisionTypeAnswer, Answers: map[string]string{"用哪个端口?": "8080"}}, model.DecisionViaAPI)
	require.NoError(t, err)

	res := <-done
	raw := requireAllow(t, res)
	assert.Contains(t, raw, `"behavior":"allow"`)
	assert.Contains(t, raw, `"answers":{"用哪个端口?":"8080"}`)
	assert.Contains(t, raw, `"questions":[{`)

	var reloaded model.Request
	require.NoError(t, h.DB.Where("id = ?", row.ID).First(&reloaded).Error)
	assert.Equal(t, model.RequestStatusAnswered, reloaded.Status)
}

// TestHoldPlanApproved 计划被同意：updatedInput 是正文里的 plan。
func TestHoldPlanApproved(t *testing.T) {
	h := start(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan servicesrequests.AwaitResult, 1)
	go func() {
		in := h.awaitInput("sess-1")
		in.Payload.ToolName = "ExitPlanMode"
		in.Payload.ToolInput = []byte(`{"plan":"重构请求层"}`)
		res, err := h.Svc.AwaitPermission(ctx, in)
		if err == nil {
			done <- res
		}
	}()
	var row model.Request
	require.Eventually(t, func() bool {
		return h.DB.Where("claude_session_id = ? AND status = ?", "sess-1", model.RequestStatusPending).
			First(&row).Error == nil
	}, 2*time.Second, 5*time.Millisecond)
	_, err := h.Svc.ApplyDecision(context.Background(), h.UserID, row.ID,
		model.DecisionInput{Type: model.DecisionTypeAllow}, model.DecisionViaWeb)
	require.NoError(t, err)
	res := <-done
	raw := requireAllow(t, res)
	assert.Contains(t, raw, `"updatedInput":{"plan":"重构请求层"}`)
	var reloaded model.Request
	require.NoError(t, h.DB.Where("id = ?", row.ID).First(&reloaded).Error)
	assert.Equal(t, model.RequestStatusAnswered, reloaded.Status, "计划审批的同意记 answered（system-design 2.1）")
	assert.Equal(t, model.RequestKindPlan, reloaded.Kind)
	assert.Equal(t, model.DecisionTypeAllow, reloaded.DecisionType)
}

// strPtr2 构造字符串指针（测试用）。
func strPtr2(s string) *string { return &s }
