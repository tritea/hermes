// EndActiveSessionsByToken 返回被结束行的仓储用例（票 35）：只有该 Token
// 名下 running/waiting 且未记结束的行进返回清单，与库内终态一致——idle、
// 已 ended 与别的 Token 的行不动。返回行带属主（发布方需要 userID 发布事
// 件）。先查后改（仓库既有写法）：候选集只取未结束行，更新按同一状态条
// 件收敛，返回的清单按库内读回的终态为准。
package session_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/repository/session"
)

// seedSession 播种一行会话（默认 running），再按需把状态挪到指定状态。
func seedSession(t *testing.T, store *session.Store, ctx context.Context, id, tokenID, key, state string) {
	t.Helper()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fresh := model.ClaudeSession{
		ID: id, UserID: "u1", APITokenID: tokenID, SessionKey: key,
		State: model.ClaudeSessionStateRunning, FirstSeenAt: now, CreatedAt: now,
	}
	_, _, err := store.UpsertClaudeSessionByKey(ctx, &fresh, model.ClaudeSessionPatch{})
	require.NoError(t, err)
	if state != model.ClaudeSessionStateRunning {
		at := now
		var endedAt *time.Time
		if state == model.ClaudeSessionStateEnded {
			endedAt = &at
		}
		require.NoError(t, store.UpdateAgentSessionState(ctx, "u1", id, "", state, endedAt))
	}
}

// TestEndActiveSessionsByTokenReturnsEndedRows 钉住返回清单的口径：同一
// Token 名下只有 running/waiting 且未记结束的行进清单并标 ended；idle
// （会话等下一条消息）、已 ended 与别的 Token 的行不动。返回行带属主，
// 第二遍调用返回空（幂等）。
func TestEndActiveSessionsByTokenReturnsEndedRows(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	tokenID := newID()

	seedSession(t, h.Store, ctx, "row-run", tokenID, "k1", model.ClaudeSessionStateRunning)
	seedSession(t, h.Store, ctx, "row-wait", tokenID, "k2", model.ClaudeSessionStateWaiting)
	seedSession(t, h.Store, ctx, "row-idle", tokenID, "k3", model.ClaudeSessionStateIdle)
	seedSession(t, h.Store, ctx, "row-done", tokenID, "k4", model.ClaudeSessionStateEnded)
	seedSession(t, h.Store, ctx, "row-other", "tok-other", "k5", model.ClaudeSessionStateRunning)

	endAt := time.Date(2026, 1, 1, 0, 1, 0, 0, time.UTC)
	ended, err := h.Store.EndActiveSessionsByToken(ctx, tokenID, endAt)
	require.NoError(t, err)
	require.Len(t, ended, 2, "只有该 Token 名下 running/waiting 的两行被结束")

	got := map[string]model.ClaudeSession{}
	for _, row := range ended {
		got[row.ID] = row
		assert.Equal(t, "u1", row.UserID, "发布方需要属主")
		assert.Equal(t, model.ClaudeSessionStateEnded, row.State)
	}
	require.Contains(t, got, "row-run")
	require.Contains(t, got, "row-wait")

	// 库内终态：被结束的两行带 ended_at；idle/别的 Token 行不动。
	var rowRun, rowWait, rowIdle, rowOther model.ClaudeSession
	require.NoError(t, h.DB.Where("id = ?", "row-run").First(&rowRun).Error)
	require.NoError(t, h.DB.Where("id = ?", "row-wait").First(&rowWait).Error)
	require.NoError(t, h.DB.Where("id = ?", "row-idle").First(&rowIdle).Error)
	require.NoError(t, h.DB.Where("id = ?", "row-other").First(&rowOther).Error)
	require.NotNil(t, rowRun.EndedAt, "被结束的行必须记 ended_at")
	require.NotNil(t, rowWait.EndedAt)
	assert.True(t, rowRun.EndedAt.Equal(endAt))
	assert.Equal(t, model.ClaudeSessionStateIdle, rowIdle.State, "idle 行不动")
	assert.Nil(t, rowIdle.EndedAt)
	assert.Equal(t, model.ClaudeSessionStateRunning, rowOther.State, "别的 Token 的行不动")

	// 幂等：再调一次返回空清单。
	again, err := h.Store.EndActiveSessionsByToken(ctx, tokenID, endAt)
	require.NoError(t, err)
	assert.Empty(t, again, "已结束的行不再进清单（幂等）")
}
