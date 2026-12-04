// AbandonStaleRequests 的服务层用例（票 15 的每分钟兜底）：
// 等待窗口已过去超过宽限的 pending 转 abandoned，回应记 none。
package requests_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// seedPendingWithWait 用仓储种一条 pending 请求，等待窗口由参数给。
func (h *harness) seedPendingWithWait(t *testing.T, sessionID string, waitUntil time.Time) model.Request {
	t.Helper()
	now := h.Clock.Now()
	req := model.Request{
		ID: newRequestIDForTest(), UserID: h.UserID, ClaudeSessionID: sessionID,
		Kind: model.RequestKindPermission, Status: model.RequestStatusPending,
		HookEvent: model.HookEventPermissionRequest, ToolName: "Bash",
		Summary: "npm test", Content: []byte(`{"command":"npm test"}`),
		WaitUntil: &waitUntil, CreatedAt: now,
	}
	require.NoError(t, h.Store.CreateRequest(context.Background(), &req))
	return req
}

// TestAbandonStaleRequests 超过宽限的转 abandoned；没超过的不动；
// 终态不动。
func TestAbandonStaleRequests(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	stale := h.seedPendingWithWait(t, "sess-1", h.Clock.Now().Add(-3*time.Minute))
	fresh := h.seedPendingWithWait(t, "sess-1", h.Clock.Now().Add(-time.Minute))
	done := h.seedPendingWithWait(t, "sess-1", h.Clock.Now().Add(-10*time.Minute))
	require.NoError(t, h.DB.Model(&model.Request{}).Where("id = ?", done.ID).
		Update("status", model.RequestStatusApproved).Error)

	n, err := h.Svc.AbandonStaleRequests(ctx, 2*time.Minute)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n, "只有超过宽限的 pending 被标走")

	row, err := h.Store.GetRequestByID(ctx, h.UserID, stale.ID)
	require.NoError(t, err)
	assert.Equal(t, model.RequestStatusAbandoned, row.Status)
	assert.Equal(t, model.ResponseStatusNone, row.ResponseStatus)

	row, err = h.Store.GetRequestByID(ctx, h.UserID, fresh.ID)
	require.NoError(t, err)
	assert.Equal(t, model.RequestStatusPending, row.Status, "宽限内的留给持有调用先处理")

	row, err = h.Store.GetRequestByID(ctx, h.UserID, done.ID)
	require.NoError(t, err)
	assert.Equal(t, model.RequestStatusApproved, row.Status, "终态不动")
}

// newRequestIDForTest 生成 UUIDv7；熵不足退回 v4。
func newRequestIDForTest() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}
