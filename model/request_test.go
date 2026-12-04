package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestTableName(t *testing.T) {
	assert.Equal(t, "requests", Request{}.TableName())
}

// TestIsRequestTerminal 终态判定：pending 之外全部终态，终态不可再变
// （system-design 2.1，票 07 验收清单第 6 条）。
func TestIsRequestTerminal(t *testing.T) {
	cases := []struct {
		status   string
		terminal bool
	}{
		{RequestStatusPending, false},
		{RequestStatusApproved, true},
		{RequestStatusDenied, true},
		{RequestStatusDeniedInterrupt, true},
		{RequestStatusAnswered, true},
		{RequestStatusHandedBack, true},
		{RequestStatusExpired, true},
		{RequestStatusDeniedTimeout, true},
		{RequestStatusClientGone, true},
		{RequestStatusAbandoned, true},
		{"未知状态", true},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.terminal, IsRequestTerminal(tc.status), "status %q", tc.status)
	}
}

// TestDecisionTargetStatus 决策类型到终态的映射：表驱动覆盖全部封闭
// 词汇（ADR-0004）与 interrupt 组合。
func TestDecisionTargetStatus(t *testing.T) {
	cases := []struct {
		name      string
		kind      string
		dtype     string
		interrupt bool
		want      string
		wantErr   bool
	}{
		{"allow", RequestKindPermission, DecisionTypeAllow, false, RequestStatusApproved, false},
		{"allow计划记answered", RequestKindPlan, DecisionTypeAllow, false, RequestStatusAnswered, false},
		{"deny", RequestKindPermission, DecisionTypeDeny, false, RequestStatusDenied, false},
		{"deny加interrupt", RequestKindPermission, DecisionTypeDeny, true, RequestStatusDeniedInterrupt, false},
		{"handback", RequestKindQuestion, DecisionTypeHandback, false, RequestStatusHandedBack, false},
		{"answer", RequestKindQuestion, DecisionTypeAnswer, false, RequestStatusAnswered, false},
		{"answer不接受interrupt", RequestKindQuestion, DecisionTypeAnswer, true, "", true},
		{"handback不接受interrupt", RequestKindPermission, DecisionTypeHandback, true, "", true},
		{"未知类型", RequestKindPermission, "maybe", false, "", true},
		{"空类型", RequestKindPermission, "", false, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DecisionTargetStatus(tc.kind, tc.dtype, tc.interrupt)
			if tc.wantErr {
				require.Error(t, err)
				assert.Empty(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestTimeoutTargetStatus 等待窗口结束的去向：开启超时拒绝 → denied_timeout，
// 否则 expired（票 07 验收清单第 3 条）。
func TestTimeoutTargetStatus(t *testing.T) {
	assert.Equal(t, RequestStatusExpired, TimeoutTargetStatus(false))
	assert.Equal(t, RequestStatusDeniedTimeout, TimeoutTargetStatus(true))
}

// TestRequestPatchDefaults 零值 patch 不携带任何字段：repository 据此
// 跳过空更新。
func TestRequestPatchDefaults(t *testing.T) {
	var p RequestPatch
	assert.Nil(t, p.DecidedAt)
	assert.Nil(t, p.RespondedAt)
	assert.Empty(t, p.Status)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	p.DecidedAt = &now
	require.NotNil(t, p.DecidedAt)
	assert.True(t, p.DecidedAt.Equal(now))
}
