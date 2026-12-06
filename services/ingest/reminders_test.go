// 票 P2-02 的入口用例：StopFailure 与 Notification（permission_prompt）。
// 黑盒矩阵：值守开/关、有/无 pending、其它 notification_type 回空。
package ingest_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// submitStopFailure 上报一次 stop-failure，返回回应原文与入口记录。
func (h *harness) submitStopFailure(t *testing.T, raw string) (string, model.HookEvent) {
	t.Helper()
	resp, rec, err := h.Svc.Ingest(ctxIP(), h.report("stop-failure", []byte(raw)))
	require.NoError(t, err)
	encoded, err := model.EncodeHookResponse(resp)
	require.NoError(t, err)
	return string(encoded), rec
}

// submitNotification 上报一次 notification，返回回应原文与入口记录。
func (h *harness) submitNotification(t *testing.T, raw string) (string, model.HookEvent) {
	t.Helper()
	resp, rec, err := h.Svc.Ingest(ctxIP(), h.report("notification", []byte(raw)))
	require.NoError(t, err)
	encoded, err := model.EncodeHookResponse(resp)
	require.NoError(t, err)
	return string(encoded), rec
}

// seedPendingRequest 直接种一条 pending 请求行（绕开请求协调：协调域由
// 其它工作流改动中）。
func (h *harness) seedPendingRequest(t *testing.T, sessionID string) model.Request {
	t.Helper()
	row := model.Request{
		ID:              newID(),
		UserID:          h.Token.UserID,
		ClaudeSessionID: sessionID,
		Kind:            model.RequestKindPermission,
		Status:          model.RequestStatusPending,
		HookEvent:       model.HookEventPermissionRequest,
		ToolName:        "Bash",
		Summary:         "ls",
		CreatedAt:       h.Clock.Now(),
	}
	require.NoError(t, h.DB.Create(&row).Error)
	return row
}

// noticeOf 按 ID 取解密后的提醒行（正文按记录加密，票 15）。
func noticeOf(t *testing.T, h *harness, noticeID string) model.Notice {
	t.Helper()
	row, err := h.NoticeStore.GetNoticeByID(context.Background(), h.Token.UserID, noticeID)
	require.NoError(t, err)
	return *row
}

// TestIngestStopFailureNotifiesImmediately 异常结束：建 turn_failed 提醒、
// 通知立即入队（无宽限、无挂起），会话落 idle，回 {} 记 passed。值守
// 开关不影响这条路径：StopFailure 不能续做，任何取值都不挂起。
func TestIngestStopFailureNotifiesImmediately(t *testing.T) {
	for _, watch := range []bool{false, true} {
		name := "watch-off"
		if watch {
			name = "watch-on"
		}
		t.Run(name, func(t *testing.T) {
			h := startFull(t)
			h.Token.WatchMode = watch
			base := h.Clock.Now()

			out, rec := h.submitStopFailure(t, `{"session_id":"fail-sess","cwd":"/x/demo","error":"API Error 529","last_assistant_message":"写到一半"}`)
			assert.Equal(t, "{}", out, "异常结束立即回空回应，值守开启也不挂起")
			assert.Equal(t, model.HookOutcomePassed, rec.Outcome)

			var raw model.Notice
			require.NoError(t, h.DB.Where("user_id = ?", h.Token.UserID).First(&raw).Error)
			notice := noticeOf(t, h, raw.ID)
			assert.Equal(t, model.NoticeKindTurnFailed, notice.Kind)
			assert.Equal(t, model.NoticeTitleTurnFailed, notice.Title)
			assert.Contains(t, string(notice.Body), "API Error 529")
			assert.Nil(t, notice.HoldEndedAt, "异常结束的提醒与值守挂起无关")

			rows := outboxRows(t, h)
			require.NotEmpty(t, rows, "异常结束必须入队通知")
			for _, row := range rows {
				assert.Equal(t, model.OutboxKindNoticeFinished, row.Kind)
				assert.True(t, row.NotBefore.Equal(base), "通知立即发出（无宽限）")
			}

			var sess model.ClaudeSession
			require.NoError(t, h.DB.Where("session_key = ?", "fail-sess").First(&sess).Error)
			assert.Equal(t, model.ClaudeSessionStateIdle, sess.State, "异常结束把会话置 idle")
			assert.Nil(t, sess.FollowupUntil, "不开追问窗口")
		})
	}
}

// TestIngestStopFailureBodyTruncated 正文超长按提醒上限截断。
func TestIngestStopFailureBodyTruncated(t *testing.T) {
	h := startFull(t)
	long := make([]byte, 0, 5000*3)
	for i := 0; i < 5000; i++ {
		long = append(long, "字"...)
	}
	out, _ := h.submitStopFailure(t, `{"session_id":"long-fail","error":"`+string(long)+`"}`)
	assert.Equal(t, "{}", out)

	var raw model.Notice
	require.NoError(t, h.DB.Where("user_id = ?", h.Token.UserID).First(&raw).Error)
	notice := noticeOf(t, h, raw.ID)
	assert.Len(t, []rune(string(notice.Body)), model.NoticeBodyMaxChars, "正文截断到 4000 字符")
}

// TestIngestStopFailureDegraded 提醒不可用（notices 为 nil）：登记会话后
// 立即回空回应（失败即退回，与其它降级路径一致）。
func TestIngestStopFailureDegraded(t *testing.T) {
	h := start(t)
	resp, rec, err := h.Svc.Ingest(ctxIP(), h.report("stop-failure",
		[]byte(`{"session_id":"degraded","cwd":"/x/y","error":"boom"}`)))
	require.NoError(t, err)
	encoded, err := model.EncodeHookResponse(resp)
	require.NoError(t, err)
	assert.Equal(t, "{}", string(encoded))
	assert.Equal(t, model.HookOutcomePassed, rec.Outcome)

	var notices int64
	require.NoError(t, h.DB.Model(&model.Notice{}).Count(&notices).Error)
	assert.Zero(t, notices)
}

// TestIngestNotificationPermissionPromptNoPending 没有挂着的请求：建
// permission_prompt_seen 提醒、通知立即入队，回 {} 记 passed。
func TestIngestNotificationPermissionPromptNoPending(t *testing.T) {
	h := startFull(t)
	base := h.Clock.Now()

	out, rec := h.submitNotification(t, `{"session_id":"prompt-sess","notification_type":"permission_prompt"}`)
	assert.Equal(t, "{}", out)
	assert.Equal(t, model.HookOutcomePassed, rec.Outcome)

	var raw model.Notice
	require.NoError(t, h.DB.Where("user_id = ?", h.Token.UserID).First(&raw).Error)
	notice := noticeOf(t, h, raw.ID)
	assert.Equal(t, model.NoticeKindPermissionPromptSeen, notice.Kind)
	assert.Equal(t, model.NoticeTitlePermissionPromptSeen, notice.Title)
	assert.Equal(t, model.NoticeBodyPermissionPromptSeen, string(notice.Body))

	rows := outboxRows(t, h)
	require.NotEmpty(t, rows)
	for _, row := range rows {
		assert.True(t, row.NotBefore.Equal(base), "通知立即发出")
	}

	// 会话行已登记（状态不被提醒分支改动）。
	var sess model.ClaudeSession
	require.NoError(t, h.DB.Where("session_key = ?", "prompt-sess").First(&sess).Error)
	assert.Equal(t, model.ClaudeSessionStateRunning, sess.State)
}

// TestIngestNotificationPermissionPromptDedupedByPending 该会话已有 pending
// 请求（PermissionRequest 已接住这次确认）：去重——回 {} 不建提醒不入队，
// 也不把挂着的请求过期掉。
func TestIngestNotificationPermissionPromptDedupedByPending(t *testing.T) {
	h := startFull(t)
	// 先登记会话（拿到会话行 ID），再种一条 pending 请求。
	_, regRec := h.submit(t, "held-sess")
	require.NotEmpty(t, regRec.ClaudeSessionID)
	h.seedPendingRequest(t, regRec.ClaudeSessionID)

	out, rec := h.submitNotification(t, `{"session_id":"held-sess","notification_type":"permission_prompt"}`)
	assert.Equal(t, "{}", out)
	assert.Equal(t, model.HookOutcomePassed, rec.Outcome)

	var notices int64
	require.NoError(t, h.DB.Model(&model.Notice{}).Count(&notices).Error)
	assert.Zero(t, notices, "pending 请求已接住确认，不重复提醒")
	assert.Empty(t, outboxRows(t, h), "也不入队通知")

	// 挂着的请求没有被动过（去重查询在“本地先处理判定”之前分派）。
	var pending int64
	require.NoError(t, h.DB.Model(&model.Request{}).
		Where("status = ?", model.RequestStatusPending).Count(&pending).Error)
	assert.Equal(t, int64(1), pending)
}

// TestIngestNotificationOtherTypesUnhandled 其它 notification_type 按未知
// 事件回空（现状不变）：不登记会话、不建提醒，入口记录记 unhandled。
func TestIngestNotificationOtherTypesUnhandled(t *testing.T) {
	for _, typ := range []string{"idle_prompt", ""} {
		t.Run(fmt.Sprintf("type-%s", typ), func(t *testing.T) {
			h := startFull(t)
			body := `{"session_id":"idle-sess","notification_type":"` + typ + `"}`
			out, rec := h.submitNotification(t, body)
			assert.Equal(t, "{}", out)
			assert.Equal(t, model.HookOutcomeUnhandled, rec.Outcome)
			assert.Empty(t, rec.ClaudeSessionID, "未知类型不登记会话")

			var sessions, notices int64
			require.NoError(t, h.DB.Model(&model.ClaudeSession{}).Count(&sessions).Error)
			require.NoError(t, h.DB.Model(&model.Notice{}).Count(&notices).Error)
			assert.Zero(t, sessions)
			assert.Zero(t, notices)
		})
	}
}

// TestIngestUserPromptSubmitStoresTitle session_title 只在自定义标题时
// 落会话行；没有标题键的后续上报不清掉已有标题。
func TestIngestUserPromptSubmitStoresTitle(t *testing.T) {
	h := startFull(t)

	out, _ := h.submit(t, "titled-sess")
	require.Equal(t, "{}", out, "预热一次会话行")

	titled := `{"session_id":"titled-sess","cwd":"/home/x/demo","session_title":"修复登录页"}`
	resp, _, err := h.Svc.Ingest(ctxIP(), h.report("user-prompt-submit", []byte(titled)))
	require.NoError(t, err)
	encoded, err := model.EncodeHookResponse(resp)
	require.NoError(t, err)
	assert.Equal(t, "{}", string(encoded))

	var sess model.ClaudeSession
	require.NoError(t, h.DB.Where("session_key = ?", "titled-sess").First(&sess).Error)
	assert.Equal(t, "修复登录页", sess.Title)

	// 没带 session_title 的上报不清掉标题。
	plain := `{"session_id":"titled-sess","cwd":"/home/x/demo"}`
	_, _, err = h.Svc.Ingest(ctxIP(), h.report("user-prompt-submit", []byte(plain)))
	require.NoError(t, err)
	var again model.ClaudeSession
	require.NoError(t, h.DB.Where("session_key = ?", "titled-sess").First(&again).Error)
	assert.Equal(t, "修复登录页", again.Title)
}
