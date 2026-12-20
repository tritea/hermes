package ingest_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"context"
	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
	servicesingest "git.podcode.net/podcode/hermes/services/ingest"
)

// failingSessions 与 failingEvents 模拟数据库不可用：响应仍必须是空回应。
type failingSessions struct{}

func (failingSessions) UpsertClaudeSessionByKey(context.Context, *model.ClaudeSession, model.ClaudeSessionPatch) (*model.ClaudeSession, bool, error) {
	return nil, false, fmt.Errorf("db down")
}

func (failingSessions) GetClaudeSessionByKey(context.Context, string, string, string, string) (*model.ClaudeSession, error) {
	return nil, fmt.Errorf("db down")
}

type failingEvents struct{ calls int }

func (f *failingEvents) CreateHookEvent(_ context.Context, _ *model.HookEvent) error {
	f.calls++
	return fmt.Errorf("db down")
}

func (f *failingEvents) FinalizeHookEvent(_ context.Context, _ *model.HookEvent) (bool, error) {
	f.calls++
	return false, fmt.Errorf("db down")
}

// TestIngestUserPromptSubmit 提交提示词：登记会话（运行中）、更新最近本地
// 活动、入口记录 passed、回应是空对象（api.md 第 4 节）。
func TestIngestUserPromptSubmit(t *testing.T) {
	h := start(t)
	body := `{"session_id":"e57e4a57-04fd-45dd-823f-50a2f9353c63","cwd":"/home/x/demo","prompt":"你好"}`
	resp, rec, err := h.Svc.Ingest(ctxIP(), h.report("user-prompt-submit", []byte(body)))
	require.NoError(t, err)
	encoded, err := model.EncodeHookResponse(resp)
	require.NoError(t, err)
	assert.Equal(t, "{}", string(encoded))

	assert.Equal(t, model.HookEventUserPromptSubmit, rec.Event)
	assert.Equal(t, model.HookOutcomePassed, rec.Outcome)
	assert.Equal(t, 200, rec.HTTPStatus)
	assert.Equal(t, h.Token.UserID, rec.UserID)
	assert.Equal(t, h.Token.ID, rec.APITokenID)
	assert.NotEqual(t, "", rec.ClaudeSessionID)
	assert.NotEqual(t, "", rec.RequestID)

	var sess model.ClaudeSession
	require.NoError(t, h.DB.Where("id = ?", rec.ClaudeSessionID).First(&sess).Error)
	assert.Equal(t, "e57e4a57-04fd-45dd-823f-50a2f9353c63", sess.SessionKey)
	assert.Equal(t, "demo", sess.ProjectName)
	assert.Equal(t, model.ClaudeSessionStateRunning, sess.State)
	require.NotNil(t, sess.LastLocalPromptAt)
	assert.True(t, sess.LastLocalPromptAt.Equal(h.Clock.Now()))
	require.NotNil(t, sess.LastEventAt)
}

// TestIngestPermissionRequestThenStopThenEnd 权限请求 → 一轮结束 → 会话结束：
// 状态按事件推进；SessionEnd 只记时间点不进终态；同键复用同一行。
func TestIngestPermissionRequestThenStopThenEnd(t *testing.T) {
	h := start(t)
	base := `{"session_id":"s1","cwd":"/home/x/demo"`
	prBody := base + `,"tool_name":"Bash","tool_input":{"command":"ls"},"permission_mode":"plan"}`
	resp, _, err := h.Svc.Ingest(ctxIP(), h.report("permission-request", []byte(prBody)))
	require.NoError(t, err)
	encoded, _ := model.EncodeHookResponse(resp)
	assert.Equal(t, "{}", string(encoded), "协调器缺位时降级：登记后立即回空回应（失败即退回）")

	var sess model.ClaudeSession
	require.NoError(t, h.DB.First(&sess).Error)
	assert.Equal(t, "plan", sess.PermissionMode)
	assert.Equal(t, model.ClaudeSessionStateWaiting, sess.State,
		"PermissionRequest 后会话在等待期是 waiting（system-design 3.1）")

	h.Clock.Advance(time.Minute)
	_, _, err = h.Svc.Ingest(ctxIP(), h.report("stop", []byte(base+`,"stop_hook_active":false,"last_assistant_message":"完成","background_tasks":[]}`)))
	require.NoError(t, err)
	require.NoError(t, h.DB.First(&sess).Error)
	assert.Equal(t, model.ClaudeSessionStateIdle, sess.State)

	h.Clock.Advance(time.Minute)
	_, _, err = h.Svc.Ingest(ctxIP(), h.report("session-end", []byte(`{"session_id":"s1","reason":"other"}`)))
	require.NoError(t, err)
	require.NoError(t, h.DB.First(&sess).Error)
	require.NotNil(t, sess.EndedAt)
	assert.True(t, sess.EndedAt.Equal(h.Clock.Now()))
	assert.Equal(t, model.ClaudeSessionStateIdle, sess.State, "会话不进入终态")
}

// TestIngestResumeAfterEnd 会话结束后同键再来：同一行沿用，ended_at 清掉。
func TestIngestResumeAfterEnd(t *testing.T) {
	h := start(t)
	_, _, err := h.Svc.Ingest(ctxIP(), h.report("user-prompt-submit", []byte(`{"session_id":"s1","cwd":"/x/y"}`)))
	require.NoError(t, err)
	var sess model.ClaudeSession
	require.NoError(t, h.DB.First(&sess).Error)
	rowID := sess.ID

	// 每次重读用新结构体：复用旧结构体会把非零字段变成查询条件（GORM 语义）。
	h.Clock.Advance(time.Minute)
	_, _, err = h.Svc.Ingest(ctxIP(), h.report("session-end", []byte(`{"session_id":"s1"}`)))
	require.NoError(t, err)
	var afterEnd model.ClaudeSession
	require.NoError(t, h.DB.First(&afterEnd).Error)
	require.NotNil(t, afterEnd.EndedAt)

	h.Clock.Advance(time.Minute)
	_, _, err = h.Svc.Ingest(ctxIP(), h.report("user-prompt-submit", []byte(`{"session_id":"s1"}`)))
	require.NoError(t, err)
	var resumed model.ClaudeSession
	require.NoError(t, h.DB.First(&resumed).Error)
	assert.Equal(t, rowID, resumed.ID, "同一会话标识复用同一行")
	assert.Nil(t, resumed.EndedAt)
	assert.Equal(t, model.ClaudeSessionStateRunning, resumed.State)

	var count int64
	require.NoError(t, h.DB.Model(&model.ClaudeSession{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

// TestIngestUnhandledAndFailed 未处理事件与无法处理的载荷：只回空回应，
// 不登记会话；入口记录分别是 unhandled 与 failed。
func TestIngestUnhandledAndFailed(t *testing.T) {
	h := start(t)

	resp, rec, err := h.Svc.Ingest(ctxIP(), h.report("PreToolUse", []byte(`{"session_id":"s1","tool_name":"Bash"}`)))
	require.NoError(t, err)
	encoded, _ := model.EncodeHookResponse(resp)
	assert.Equal(t, "{}", string(encoded))
	assert.Equal(t, "PreToolUse", rec.Event, "路径段原样进入口记录")
	assert.Equal(t, model.HookOutcomeUnhandled, rec.Outcome)
	assert.Equal(t, "", rec.ClaudeSessionID)

	resp, rec, err = h.Svc.Ingest(ctxIP(), h.report("SessionStart", []byte(`{"session_id":"s1"}`)))
	require.NoError(t, err)
	assert.Equal(t, model.HookOutcomeUnhandled, rec.Outcome)

	resp, rec, err = h.Svc.Ingest(ctxIP(), h.report("user-prompt-submit", []byte(`{"cwd":"/x"}`)))
	require.NoError(t, err)
	encoded, _ = model.EncodeHookResponse(resp)
	assert.Equal(t, "{}", string(encoded), "无法处理也回空回应")
	assert.Equal(t, model.HookOutcomeFailed, rec.Outcome)
	assert.Equal(t, "", rec.ClaudeSessionID)

	resp, rec, err = h.Svc.Ingest(ctxIP(), h.report("stop", []byte(`{"session_id":`)))
	require.NoError(t, err)
	assert.Equal(t, model.HookOutcomeFailed, rec.Outcome)

	var sessions, events int64
	require.NoError(t, h.DB.Model(&model.ClaudeSession{}).Count(&sessions).Error)
	require.NoError(t, h.DB.Model(&model.HookEvent{}).Count(&events).Error)
	assert.Equal(t, int64(0), sessions, "未处理与失败都不登记会话")
	assert.Equal(t, int64(4), events, "每条上报都有入口记录")
}

// TestIngestDegradedStores 降级仓储：会话登记失败或入口记录失败都不改变
// 回应——失败即退回，Claude Code 回到本来的行为（architecture 第 1 节）。
func TestIngestDegradedStores(t *testing.T) {
	body := []byte(`{"session_id":"s1","cwd":"/x/y"}`)

	t.Run("会话仓储不可用", func(t *testing.T) {
		h := startWith(t, failingSessions{}, nil)
		resp, rec, err := h.Svc.Ingest(ctxIP(), h.report("user-prompt-submit", body))
		require.NoError(t, err)
		encoded, _ := model.EncodeHookResponse(resp)
		assert.Equal(t, "{}", string(encoded))
		assert.Equal(t, model.HookOutcomePassed, rec.Outcome)
		assert.Equal(t, "", rec.ClaudeSessionID, "登记失败就没有会话 ID")
	})

	t.Run("入口记录不可用", func(t *testing.T) {
		events := &failingEvents{}
		h := startWith(t, nil, events)
		resp, rec, err := h.Svc.Ingest(ctxIP(), h.report("user-prompt-submit", body))
		require.NoError(t, err)
		encoded, _ := model.EncodeHookResponse(resp)
		assert.Equal(t, "{}", string(encoded))
		assert.Equal(t, 1, events.calls)
		assert.Equal(t, model.HookOutcomePassed, rec.Outcome, "记录照常构造，只是没写进库")
	})
}

// TestAllowReportLimit 每 Token 每分钟 120 次：第 121 次是 429 业务错误，
// 带 retry_after；窗口过去恢复；不同 Token 各自计数。
func TestAllowReportLimit(t *testing.T) {
	h := start(t)
	for i := 0; i < servicesingest.HookReportLimitPerTokenPerMinute; i++ {
		require.NoError(t, h.Svc.AllowReport(h.Token.ID), "第 %d 次应放行", i+1)
	}
	err := h.Svc.AllowReport(h.Token.ID)
	require.Error(t, err)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 429, e.Status)
	assert.Equal(t, model.CodeRateLimited, e.Code)
	assert.Greater(t, e.RetryAfter, time.Duration(0))

	// 另一条 Token 不受影响。
	other := &model.APIToken{ID: "other-token"}
	assert.NoError(t, h.Svc.AllowReport(other.ID))

	// 窗口过去：恢复放行。
	h.Clock.Advance(time.Minute + time.Second)
	assert.NoError(t, h.Svc.AllowReport(h.Token.ID))
}

// TestDecodeJSONStillValid 编解码配套：服务输出能被 json 解析（封闭回应
// 是合法 JSON，不需要包络）。
func TestDecodeJSONStillValid(t *testing.T) {
	h := start(t)
	resp, _, err := h.Svc.Ingest(ctxIP(), h.report("session-end", []byte(`{"session_id":"s1","reason":"clear"}`)))
	require.NoError(t, err)
	encoded, err := model.EncodeHookResponse(resp)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(encoded, &out))
	assert.Empty(t, out)
	assert.True(t, errors.Is(nil, nil), "保持 errors 导入（哨兵断言在其它用例）")
}
