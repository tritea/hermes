package requests_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
	servicesrequests "git.podcode.net/podcode/hermes/services/requests"
)

// histRow 构造一条统计输入行：默认 permission/Bash + web allow，
// 其余维度由调用方给。
func histRow(id, status, tool, token, project string, created time.Time, decided *time.Time, flags []string) model.RequestHistoryRow {
	return model.RequestHistoryRow{
		ID: id, CreatedAt: created, Kind: model.RequestKindPermission,
		Status: status, ToolName: tool, Summary: "npm test",
		RiskFlags:   flags,
		DecidedAt:   decided,
		ProjectName: project, TokenName: token,
	}
}

// TestComputeRequestStats 聚合口径逐项对：总数、构成、平均/中位等待、
// 超时率、本地先处理率、高风险占比、分布排序与轮次透传。
func TestComputeRequestStats(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(seconds int) *time.Time {
		tm := base.Add(time.Duration(seconds) * time.Second)
		return &tm
	}
	deny := model.DecisionTypeDeny
	rows := []model.RequestHistoryRow{
		func() model.RequestHistoryRow {
			r := histRow("r1", model.RequestStatusApproved, "Bash", "工作笔记本", "hermes", base, at(90), nil)
			r.DecisionType = model.DecisionTypeAllow
			r.DecisionVia = model.DecisionViaWeb
			return r
		}(),
		func() model.RequestHistoryRow {
			r := histRow("r2", model.RequestStatusDenied, "Bash", "工作笔记本", "hermes", base, at(30), []string{"recursive_delete"})
			r.DecisionType = deny
			r.DecisionVia = model.DecisionViaAPI
			return r
		}(),
		func() model.RequestHistoryRow {
			r := histRow("r3", model.RequestStatusDeniedTimeout, "Bash", "家里台式机", "api", base, at(5), nil)
			r.DecisionType = deny
			r.DecisionVia = model.DecisionViaSystem
			return r
		}(),
		histRow("r4", model.RequestStatusExpired, "Git", "家里台式机", "api", base.Add(-time.Hour), nil, nil),
		histRow("r5", model.RequestStatusClientGone, "Bash", "工作笔记本", "hermes", base.Add(-2*time.Hour), nil, nil),
		histRow("r6", model.RequestStatusPending, "Bash", "工作笔记本", "hermes", base.Add(-2*time.Hour), nil, nil),
	}

	stats := servicesrequests.ComputeRequestStats(rows, base.Add(-7*24*time.Hour), base, 7)

	assert.Equal(t, int64(6), stats.Total)
	assert.Equal(t, int64(1), stats.Pending)
	assert.Equal(t, int64(3), stats.Decided, "decided_at 非空的行数")
	assert.Equal(t, int64(3), stats.WaitSamples)
	assert.Equal(t, map[string]int64{
		"approved": 1, "denied": 1, "denied_timeout": 1,
		"expired": 1, "client_gone": 1, "pending": 1,
	}, stats.ByStatus)
	assert.Equal(t, map[string]int64{"allow": 1, "deny": 2}, stats.ByDecisionType)
	assert.Equal(t, map[string]int64{"web": 1, "api": 1, "system": 1}, stats.ByDecisionVia)

	// 等待样本 [90, 30, 5]：均值 125/3，中位 30。
	assert.InDelta(t, 125.0/3.0, stats.AvgWaitSeconds, 1e-9)
	assert.InDelta(t, float64(30), stats.MedianWaitSeconds, 1e-9)

	assert.Equal(t, int64(2), stats.TimeoutCount, "denied_timeout + expired")
	assert.InDelta(t, 2.0/6.0, stats.TimeoutRate, 1e-9)
	assert.Equal(t, int64(1), stats.LocalHandledCount, "client_gone 计本地先处理")
	assert.InDelta(t, 1.0/6.0, stats.LocalHandledRate, 1e-9)
	assert.Equal(t, int64(1), stats.RiskCount)
	assert.InDelta(t, 1.0/6.0, stats.RiskRate, 1e-9)

	// 分布按计数降序、同计数按键名升序。
	assert.Equal(t, []model.RequestStatBucket{
		{Key: "工作笔记本", Count: 4}, {Key: "家里台式机", Count: 2},
	}, stats.ByToken)
	assert.Equal(t, []model.RequestStatBucket{
		{Key: "hermes", Count: 4}, {Key: "api", Count: 2},
	}, stats.ByProject)
	assert.Equal(t, []model.RequestStatBucket{
		{Key: "Bash", Count: 5}, {Key: "Git", Count: 1},
	}, stats.ByTool)

	assert.Equal(t, int64(7), stats.TurnCount, "轮次计数透传")
	assert.True(t, stats.TurnCountApprox, "轮次必须带近似标注")
}

// TestComputeRequestStats_Empty 空范围全零：比率不为 NaN，分布为空数组。
func TestComputeRequestStats_Empty(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	stats := servicesrequests.ComputeRequestStats(nil, base.Add(-24*time.Hour), base, 0)
	assert.Equal(t, int64(0), stats.Total)
	assert.Equal(t, 0.0, stats.AvgWaitSeconds)
	assert.Equal(t, 0.0, stats.MedianWaitSeconds)
	assert.Equal(t, 0.0, stats.TimeoutRate)
	assert.Equal(t, 0.0, stats.LocalHandledRate)
	assert.Equal(t, 0.0, stats.RiskRate)
	assert.Empty(t, stats.ByToken)
	assert.Empty(t, stats.ByProject)
	assert.Empty(t, stats.ByTool)
	assert.Equal(t, int64(0), stats.TurnCount)
}

// TestRequestStats_Service 服务方法：行源来自真实仓储（LEFT JOIN 投影），
// 时间范围倒置按 400 validation_failed 拒绝；计数器缺席时轮次为 0。
func TestRequestStats_Service(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	base := h.Clock.Now()

	mk := func(status string, created time.Time, decided *time.Time) {
		row := &model.Request{
			ID: newID(), UserID: h.UserID, ClaudeSessionID: "stats-sess",
			Kind: model.RequestKindPermission, Status: status,
			HookEvent: model.HookEventPermissionRequest, ToolName: "Bash",
			Summary: "npm test", Content: []byte(`{}`),
			CreatedAt: created, DecidedAt: decided,
		}
		require.NoError(t, h.DB.Create(row).Error)
	}
	d := base.Add(30 * time.Second)
	mk(model.RequestStatusApproved, base, &d)
	mk(model.RequestStatusExpired, base.Add(-time.Minute), nil)

	from := base.Add(-24 * time.Hour)
	to := base.Add(time.Minute)
	stats, err := h.Svc.RequestStats(ctx, h.UserID, from, to)
	require.NoError(t, err)
	assert.Equal(t, int64(2), stats.Total)
	assert.Equal(t, int64(1), stats.Decided)
	assert.InDelta(t, 30.0, stats.AvgWaitSeconds, 1e-9)
	assert.Equal(t, int64(0), stats.TurnCount, "harness 没接轮次计数器")
	assert.True(t, stats.TurnCountApprox)

	_, err = h.Svc.RequestStats(ctx, h.UserID, to, to)
	require.Error(t, err)
	var svcErr *services.Error
	require.True(t, errors.As(err, &svcErr), "业务错误必须是 services.Error")
	assert.Equal(t, 400, svcErr.Status)
	assert.Equal(t, model.CodeValidationFailed, svcErr.Code)
}
