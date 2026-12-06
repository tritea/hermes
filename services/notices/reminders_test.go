// 票 P2-02 的提醒创建用例：turn_failed 与 permission_prompt_seen。
// permission_prompt 的去重查在创建之前：该会话已有 pending 请求就不建。
package notices_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	servicesnotices "git.podcode.net/podcode/hermes/services/notices"
)

// pendingFake 是 PendingRequestReader 的假实现：按会话 ID 返回预设答案。
type pendingFake struct {
	sessionID string
	has       bool
}

func (f pendingFake) HasPendingBySession(_ context.Context, _, sessionID string) (bool, error) {
	return f.has && (f.sessionID == "" || f.sessionID == sessionID), nil
}

// TestCreateTurnFailed 异常结束提醒：固定标题、正文截断、通知立即入队
// （not_before = now，票 P2-02 不做宽限——异常结束不能续做）。
func TestCreateTurnFailed(t *testing.T) {
	h := start(t)
	rec := &recordingEnqueuer{}
	h.Svc = servicesnotices.New(servicesnotices.Config{
		Clock: h.Clock, Tx: &h.Tx, Store: h.Store, Feed: h.Feed, Bus: h.Bus,
		Notifications: rec,
	})
	base := h.Clock.Now()

	row, err := h.Svc.CreateTurnFailed(context.Background(), servicesnotices.TurnFailedInput{
		UserID:               h.User,
		ClaudeSessionID:      "sess-fail",
		Error:                "API Error 500",
		LastAssistantMessage: "写到一半",
	})
	require.NoError(t, err)
	assert.Equal(t, model.NoticeKindTurnFailed, row.Kind)
	assert.Equal(t, model.NoticeTitleTurnFailed, row.Title)
	assert.Equal(t, "API Error 500\n\n写到一半", string(row.Body))

	// 通知立即入队：not_before 是现在，不是宽限之后。
	require.Len(t, rec.calls, 1)
	assert.Equal(t, row.ID, rec.calls[0])
	require.Len(t, rec.notBefore, 1)
	assert.True(t, rec.notBefore[0].Equal(base), "通知立即发出")

	// 事件流里是同一个 notice.created 通道（页面长轮询分派按 kind 渲染）。
	var ev model.UserEvent
	require.NoError(t, h.DB.Where("user_id = ?", h.User).Order("seq DESC").First(&ev).Error)
	assert.Equal(t, string(model.UserEventNoticeCreated), ev.Type)
	assert.Equal(t, row.ID, ev.RefID)

	// 空载荷：两个字段都空时正文为空，提醒行照常创建。
	empty, err := h.Svc.CreateTurnFailed(context.Background(), servicesnotices.TurnFailedInput{
		UserID: h.User, ClaudeSessionID: "sess-fail",
	})
	require.NoError(t, err)
	assert.Equal(t, "", string(empty.Body))
}

// TestNotifyPermissionPromptSeen 没有 pending 请求时创建提醒并立即入队；
// 已有 pending 请求时去重：不建提醒、不入队。
func TestNotifyPermissionPromptSeen(t *testing.T) {
	t.Run("没有pending时创建", func(t *testing.T) {
		h := start(t)
		rec := &recordingEnqueuer{}
		h.Svc = servicesnotices.New(servicesnotices.Config{
			Clock: h.Clock, Tx: &h.Tx, Store: h.Store, Feed: h.Feed, Bus: h.Bus,
			Notifications: rec, Pending: pendingFake{},
		})
		base := h.Clock.Now()

		row, err := h.Svc.NotifyPermissionPromptSeen(context.Background(), servicesnotices.PermissionPromptSeenInput{
			UserID: h.User, ClaudeSessionID: "sess-prompt",
		})
		require.NoError(t, err)
		require.NotNil(t, row)
		assert.Equal(t, model.NoticeKindPermissionPromptSeen, row.Kind)
		assert.Equal(t, model.NoticeTitlePermissionPromptSeen, row.Title)
		assert.Equal(t, model.NoticeBodyPermissionPromptSeen, string(row.Body))

		require.Len(t, rec.calls, 1)
		require.Len(t, rec.notBefore, 1)
		assert.True(t, rec.notBefore[0].Equal(base), "通知立即发出")
	})

	t.Run("已有pending时去重", func(t *testing.T) {
		h := start(t)
		rec := &recordingEnqueuer{}
		h.Svc = servicesnotices.New(servicesnotices.Config{
			Clock: h.Clock, Tx: &h.Tx, Store: h.Store, Feed: h.Feed, Bus: h.Bus,
			Notifications: rec, Pending: pendingFake{has: true},
		})

		row, err := h.Svc.NotifyPermissionPromptSeen(context.Background(), servicesnotices.PermissionPromptSeenInput{
			UserID: h.User, ClaudeSessionID: "sess-held",
		})
		require.NoError(t, err)
		assert.Nil(t, row, "已有 pending 请求时不建提醒")
		assert.Empty(t, rec.calls, "也不入队通知")

		var notices int64
		require.NoError(t, h.DB.Model(&model.Notice{}).Where("user_id = ?", h.User).Count(&notices).Error)
		assert.Zero(t, notices)
	})

	t.Run("去重查询失败按没有pending处理", func(t *testing.T) {
		h := start(t)
		rec := &recordingEnqueuer{}
		// Pending 为 nil：按“没有 pending”处理（失败即退回，宁多提醒不漏）。
		h.Svc = servicesnotices.New(servicesnotices.Config{
			Clock: h.Clock, Tx: &h.Tx, Store: h.Store, Feed: h.Feed, Bus: h.Bus,
			Notifications: rec,
		})
		row, err := h.Svc.NotifyPermissionPromptSeen(context.Background(), servicesnotices.PermissionPromptSeenInput{
			UserID: h.User, ClaudeSessionID: "sess-degraded",
		})
		require.NoError(t, err)
		require.NotNil(t, row)
		assert.Len(t, rec.calls, 1)
	})
}

// TestCreateTurnFinishedStillImmediate 既有路径回归：非值守路径的通知
// 仍是立即入队（CreateTurnFinished 的 NotBefore 为 nil 时）。
func TestCreateTurnFinishedStillImmediate(t *testing.T) {
	h := start(t)
	rec := &recordingEnqueuer{}
	h.Svc = servicesnotices.New(servicesnotices.Config{
		Clock: h.Clock, Tx: &h.Tx, Store: h.Store, Feed: h.Feed, Bus: h.Bus,
		Notifications: rec,
	})
	base := h.Clock.Now()
	_, err := h.Svc.CreateTurnFinished(context.Background(), servicesnotices.TurnFinishedInput{
		UserID: h.User, ClaudeSessionID: "s1", ProjectName: "p", LastAssistantMessage: "done",
	})
	require.NoError(t, err)
	require.Len(t, rec.notBefore, 1)
	assert.True(t, rec.notBefore[0].Equal(base))
}

// 编译期保证 recordingEnqueuer 与 pendingFake 满足各自接缝。
var (
	_ interface {
		EnqueueNoticeNotificationAt(ctx context.Context, userID, noticeID string, notBefore time.Time) error
		CancelNoticeNotification(ctx context.Context, userID, noticeID, reason string) error
	} = (*recordingEnqueuer)(nil)
	_ interface {
		HasPendingBySession(ctx context.Context, userID, sessionID string) (bool, error)
	} = pendingFake{}
)
