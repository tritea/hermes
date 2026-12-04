package requests_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// TestListAndGetViews 列表与详情的服务层读路径：分页默认值与非属主 404。
func TestListAndGetViews(t *testing.T) {
	h := start(t)
	seedSessionRow(t, h.DB, "sess-v", h.UserID, h.Clock.Now())
	done, _ := h.awaitInBackground("sess-v")
	req := h.waitForPending(t, "sess-v")

	views, total, err := h.Svc.ListRequestViews(context.Background(), h.UserID, true, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, views, 1)
	assert.Equal(t, req.ID, views[0].Request.ID)

	view, err := h.Svc.GetRequestView(context.Background(), h.UserID, req.ID)
	require.NoError(t, err)
	assert.Equal(t, req.ID, view.Request.ID)

	// 非属主 404（services.Error），不泄露存在性。
	_, err = h.Svc.GetRequestView(context.Background(), "other-user", req.ID)
	var svcErr *services.Error
	require.ErrorAs(t, err, &svcErr)
	assert.Equal(t, 404, svcErr.Status)

	// 收尾挂起。
	in := model.DecisionInput{Type: model.DecisionTypeDeny}
	_, err = h.Svc.ApplyDecision(context.Background(), h.UserID, req.ID, in, model.DecisionViaWeb)
	require.NoError(t, err)
	<-done
}
