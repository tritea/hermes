// notice.updated 事件用例（票 08，spec 4.7）：标记已读与挂起结束成功
// 改行后各追加一条 notice.updated（载荷与 notice.created 同形的摘要视图，
// 不含正文）；幂等重标不再追加。词汇未扩、事件未发前这里是 RED。
package notices_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	servicesnotices "git.podcode.net/podcode/hermes/services/notices"
)

// TestNoticeUpdatedEvent_OnMarkRead 标已读成功追加一条 notice.updated：
// ref_id 指向该提醒、payload 带 read_at 当前值；已读过的再标（幂等）不再
// 追加；载荷是摘要视图，不含正文。
func TestNoticeUpdatedEvent_OnMarkRead(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	row := createNotice(t, h)

	_, page := getEvents(t, h)
	require.Len(t, page.Events, 1, "基线：只有 notice.created")

	_, err := h.Svc.MarkRead(ctx, h.User, row.ID)
	require.NoError(t, err)

	_, page = getEvents(t, h)
	require.Len(t, page.Events, 2, "标已读成功必须追加一条 notice.updated")
	ev := page.Events[1]
	assert.Equal(t, "notice.updated", ev.Type, "事件类型字面量")
	assert.Equal(t, row.ID, ev.RefID)
	require.NotNil(t, ev.Payload["read_at"], "payload 必须带 read_at 当前值")
	assert.Nil(t, ev.Payload["hold_ended_at"], "未挂起结束的提醒不带 hold_ended_at")
	_, hasBody := ev.Payload["body"]
	assert.False(t, hasBody, "事件载荷是摘要视图，不放加密正文")

	// 幂等：已读过的再标一次仍成功，但不追加事件。
	_, err = h.Svc.MarkRead(ctx, h.User, row.ID)
	require.NoError(t, err)
	_, page = getEvents(t, h)
	require.Len(t, page.Events, 2, "重复标已读不得再追加事件")
}

// TestNoticeUpdatedEvent_OnMarkHoldEnded 挂起结束（到点/续做/断开/用户
// 点结束四条路径的公共收口）追加一条 notice.updated：payload 带
// hold_ended_at 当前值；已标记过的行（幂等未改行）不再追加。
func TestNoticeUpdatedEvent_OnMarkHoldEnded(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	row := createNotice(t, h)

	_, page := getEvents(t, h)
	require.Len(t, page.Events, 1, "基线：只有 notice.created")

	require.NoError(t, h.Svc.MarkHoldEnded(ctx, h.User, row.ID))

	_, page = getEvents(t, h)
	require.Len(t, page.Events, 2, "挂起结束必须追加一条 notice.updated")
	ev := page.Events[1]
	assert.Equal(t, "notice.updated", ev.Type, "事件类型字面量")
	assert.Equal(t, row.ID, ev.RefID)
	require.NotNil(t, ev.Payload["hold_ended_at"], "payload 必须带 hold_ended_at 当前值")
	assert.Nil(t, ev.Payload["read_at"], "未读的提醒不带 read_at")
	_, hasBody := ev.Payload["body"]
	assert.False(t, hasBody, "事件载荷是摘要视图，不放加密正文")

	// 幂等：已标记过的行再标不追加事件（ADR-0007 的幂等语义不变）。
	require.NoError(t, h.Svc.MarkHoldEnded(ctx, h.User, row.ID))
	_, page = getEvents(t, h)
	require.Len(t, page.Events, 2, "重复标挂起结束不得再追加事件")
}

// createNotice 造一条 turn_finished 提醒（会话行未装配，session 块按
// “只带 id”的空块降级，与 service_test.go 的既有用例同一口径）。
func createNotice(t *testing.T, h *harness) *model.Notice {
	t.Helper()
	row, err := h.Svc.CreateTurnFinished(context.Background(), servicesnotices.TurnFinishedInput{
		UserID: h.User, ClaudeSessionID: "s1", ProjectName: "hermes", LastAssistantMessage: "第一轮",
	})
	require.NoError(t, err)
	return row
}
