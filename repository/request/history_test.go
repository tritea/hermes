package request_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// seedHistory 种一条历史行：默认 permission/Bash/"npm test"、带密文正文、
// created_at 取假时钟；细节由 mut 覆盖（时间、状态、决策、风险标记等）。
func (h *harness) seedHistory(t *testing.T, userID, sessionID string, mut func(*model.Request)) model.Request {
	t.Helper()
	req := model.Request{
		ID: newID(), UserID: userID, ClaudeSessionID: sessionID,
		Kind: model.RequestKindPermission, Status: model.RequestStatusApproved,
		HookEvent: model.HookEventPermissionRequest,
		ToolName:  "Bash", Summary: "npm test",
		Content: []byte(`{"command":"npm test"}`),
	}
	decided := h.Clock.Now().Add(90 * time.Second)
	req.DecidedAt = &decided
	req.CreatedAt = h.Clock.Now()
	req.DecisionType = model.DecisionTypeAllow
	req.DecisionVia = model.DecisionViaWeb
	if mut != nil {
		mut(&req)
	}
	if req.Content != nil {
		blob, err := h.Codec.SealRequestsContent(req.UserID, req.ID, req.Content)
		require.NoError(t, err)
		req.Content = blob
	}
	require.NoError(t, h.DB.Create(&req).Error)
	return req
}

// pubSeq 生成不重复的 Token public_id：UUIDv7 前 12 字符在同一毫秒内
// 相同，同毫秒连种两行会撞 public_id 唯一键。
var pubSeq atomic.Int64

// seedTokenSession 种一条指定 Token 的会话行与 Token 行：名称与摘要
// 由调用方给（断言投影用）。
func (h *harness) seedTokenSession(t *testing.T, userID, tokenID, sessionKey, tokenName string) model.ClaudeSession {
	t.Helper()
	now := h.Clock.Now()
	tok := model.APIToken{ID: tokenID, UserID: userID, Name: tokenName,
		PublicID: fmt.Sprintf("pub-%06d", pubSeq.Add(1)), SecretHash: []byte("x"),
		Purpose: model.APITokenPurposeHooks, CreatedAt: now}
	require.NoError(t, h.DB.Create(&tok).Error)
	sess := model.ClaudeSession{
		ID: newID(), UserID: userID, APITokenID: tokenID, SessionKey: sessionKey,
		State: model.ClaudeSessionStateWaiting, ProjectName: "hermes", CWD: "/x/hermes",
		LastEventAt: &now, FirstSeenAt: now, CreatedAt: now,
	}
	require.NoError(t, h.DB.Create(&sess).Error)
	return sess
}

// historyIDsOf 取结果行的 ID 集合，便于断言筛选命中了谁。
func historyIDsOf(rows []model.RequestHistoryRow) []string {
	ids := make([]string, 0, len(rows))
	for i := range rows {
		ids = append(ids, rows[i].ID)
	}
	return ids
}

// TestListRequestHistory_Filters 筛选矩阵：每个维度单独筛，命中的行
// 与总数都对（P2-01 验收：筛选矩阵）。
func TestListRequestHistory_Filters(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	base := h.Clock.Now()

	// UserA：三个会话、两个 Token，行覆盖各筛选维度。
	tokenA1, tokenA2 := newID(), newID()
	sessA1 := h.seedTokenSession(t, h.UserA, tokenA1, "h-sess-1", "工作笔记本")
	sessA2 := h.seedTokenSession(t, h.UserA, tokenA2, "h-sess-2", "家里台式机")
	allow := h.seedHistory(t, h.UserA, sessA1.ID, nil) // 默认：approved + web allow
	deny := h.seedHistory(t, h.UserA, sessA2.ID, func(r *model.Request) {
		r.Status = model.RequestStatusDenied
		r.DecisionType = model.DecisionTypeDeny
		r.DecisionVia = model.DecisionViaSystem
		r.Summary = "rm -rf /tmp/x"
		r.RiskFlags = []string{"recursive_delete"}
	})
	pending := h.seedHistory(t, h.UserA, sessA1.ID, func(r *model.Request) {
		r.Status = model.RequestStatusPending
		r.DecidedAt = nil
		r.DecisionType = ""
		r.DecisionVia = ""
	})
	old := h.seedHistory(t, h.UserA, sessA1.ID, func(r *model.Request) {
		r.CreatedAt = base.Add(-72 * time.Hour)
		r.Kind = model.RequestKindQuestion
		r.ToolName = "AskUserQuestion"
		r.Summary = "选择哪个端口?"
	})
	// UserB：隔离对照组。
	sessB := h.seedTokenSession(t, h.UserB, newID(), "h-sess-b", "别人的接入")
	foreign := h.seedHistory(t, h.UserB, sessB.ID, nil)

	allOf := func(f model.RequestFilter) ([]model.RequestHistoryRow, int64) {
		rows, total, err := h.Store.ListRequestHistory(ctx, h.UserA, f, 1, 50)
		require.NoError(t, err)
		return rows, total
	}

	t.Run("属主隔离", func(t *testing.T) {
		rows, total := allOf(model.RequestFilter{Status: model.RequestHistoryStatusAll})
		assert.Equal(t, int64(4), total)
		assert.NotContains(t, historyIDsOf(rows), foreign.ID)
	})

	t.Run("status_done_只含终态", func(t *testing.T) {
		rows, total := allOf(model.RequestFilter{Status: model.RequestHistoryStatusDone})
		assert.Equal(t, int64(3), total)
		assert.ElementsMatch(t, []string{allow.ID, deny.ID, old.ID}, historyIDsOf(rows))
	})

	t.Run("status_pending_只含挂起", func(t *testing.T) {
		rows, total := allOf(model.RequestFilter{Status: model.RequestHistoryStatusPending})
		assert.Equal(t, int64(1), total)
		assert.Equal(t, []string{pending.ID}, historyIDsOf(rows))
	})

	t.Run("kind", func(t *testing.T) {
		rows, total := allOf(model.RequestFilter{Status: model.RequestHistoryStatusAll, Kind: model.RequestKindQuestion})
		assert.Equal(t, int64(1), total)
		assert.Equal(t, []string{old.ID}, historyIDsOf(rows))
	})

	t.Run("tool_name_精确匹配", func(t *testing.T) {
		_, total := allOf(model.RequestFilter{Status: model.RequestHistoryStatusAll, ToolName: "Bash"})
		assert.Equal(t, int64(3), total)
		_, total = allOf(model.RequestFilter{Status: model.RequestHistoryStatusAll, ToolName: "bash"})
		assert.Equal(t, int64(0), total, "工具名精确匹配，不做大小写归一")
	})

	t.Run("session_id", func(t *testing.T) {
		rows, total := allOf(model.RequestFilter{Status: model.RequestHistoryStatusAll, SessionID: sessA2.ID})
		assert.Equal(t, int64(1), total)
		assert.Equal(t, []string{deny.ID}, historyIDsOf(rows))
	})

	t.Run("token_id_经会话关联", func(t *testing.T) {
		rows, total := allOf(model.RequestFilter{Status: model.RequestHistoryStatusAll, TokenID: tokenA1})
		assert.Equal(t, int64(3), total)
		assert.Contains(t, historyIDsOf(rows), allow.ID)
		assert.NotContains(t, historyIDsOf(rows), deny.ID)
	})

	t.Run("decision_via", func(t *testing.T) {
		rows, total := allOf(model.RequestFilter{Status: model.RequestHistoryStatusAll, DecisionVia: model.DecisionViaSystem})
		assert.Equal(t, int64(1), total)
		assert.Equal(t, []string{deny.ID}, historyIDsOf(rows))
	})

	t.Run("from_to_闭区间", func(t *testing.T) {
		rows, total := allOf(model.RequestFilter{Status: model.RequestHistoryStatusAll,
			From: &[]time.Time{base.Add(-24 * time.Hour)}[0],
			To:   &[]time.Time{base.Add(time.Minute)}[0]})
		assert.Equal(t, int64(3), total, "old 在范围外，allow/pending 命中，deny 同窗")
		assert.NotContains(t, historyIDsOf(rows), old.ID)
	})

	t.Run("risk_只取非空标记", func(t *testing.T) {
		rows, total := allOf(model.RequestFilter{Status: model.RequestHistoryStatusAll, RiskOnly: true})
		assert.Equal(t, int64(1), total)
		assert.Equal(t, []string{deny.ID}, historyIDsOf(rows))
	})

	t.Run("q_摘要子串_通配符按字面", func(t *testing.T) {
		rows, total := allOf(model.RequestFilter{Status: model.RequestHistoryStatusAll, Q: "rm -rf"})
		assert.Equal(t, int64(1), total)
		assert.Equal(t, []string{deny.ID}, historyIDsOf(rows))
		// LIKE 元字符按字面匹配：% 不得当通配符。
		_, total = allOf(model.RequestFilter{Status: model.RequestHistoryStatusAll, Q: "%"})
		assert.Equal(t, int64(0), total)
		_, total = allOf(model.RequestFilter{Status: model.RequestHistoryStatusAll, Q: "哪个端口"})
		assert.Equal(t, int64(1), total)
	})

	t.Run("组合筛选加分页", func(t *testing.T) {
		rows, total := allOf(model.RequestFilter{
			Status: model.RequestHistoryStatusDone, TokenID: tokenA1,
			From: &[]time.Time{base.Add(-24 * time.Hour)}[0],
		})
		assert.Equal(t, int64(1), total, "done+tokenA1+近24h：old 在范围外，deny 是另一条接入")
		assert.Equal(t, []string{allow.ID}, historyIDsOf(rows))
		page1, total, err := h.Store.ListRequestHistory(ctx, h.UserA, model.RequestFilter{
			Status: model.RequestHistoryStatusDone,
		}, 1, 2)
		require.NoError(t, err)
		assert.Equal(t, int64(3), total, "total 不受分页影响")
		assert.Len(t, page1, 2)
	})
}

// TestListRequestHistory_投影与会话缺失 投影行带会话/Token 摘要与
// content_available；会话行被清理的请求仍出现在历史里（LEFT JOIN），
// 摘要列为空、正文置空后 content_available=false。
func TestListRequestHistory_投影与会话缺失(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	tokenID := newID()
	sess := h.seedTokenSession(t, h.UserA, tokenID, "h-sess-proj", "工作笔记本")
	req := h.seedHistory(t, h.UserA, sess.ID, nil)
	cleared := h.seedHistory(t, h.UserA, sess.ID, func(r *model.Request) {
		r.Summary = "npm run build"
	})
	require.NoError(t, h.DB.Model(&model.Request{}).Where("id = ?", cleared.ID).
		Update("content", nil).Error)
	ghost := h.seedHistory(t, h.UserA, "ghost-session", nil)

	rows, total, err := h.Store.ListRequestHistory(ctx, h.UserA, model.RequestFilter{
		Status: model.RequestHistoryStatusAll,
	}, 1, 50)
	require.NoError(t, err)
	assert.Equal(t, int64(3), total)
	byID := map[string]model.RequestHistoryRow{}
	for i := range rows {
		byID[rows[i].ID] = rows[i]
	}
	got := byID[req.ID]
	require.NotEmpty(t, got)
	assert.Equal(t, "hermes", got.ProjectName)
	assert.Equal(t, model.ClaudeSessionStateWaiting, got.SessionState)
	assert.Equal(t, "工作笔记本", got.TokenName)
	assert.Equal(t, tokenID, got.TokenID)
	assert.True(t, got.ContentAvailable)
	assert.True(t, got.DecidedAt.After(got.CreatedAt))

	clearedRow := byID[cleared.ID]
	require.NotEmpty(t, clearedRow)
	assert.False(t, clearedRow.ContentAvailable, "正文置空后 content_available=false")

	ghostRow := byID[ghost.ID]
	require.NotEmpty(t, ghostRow, "会话行缺失的请求仍在历史里")
	assert.Empty(t, ghostRow.TokenName, "会话缺失时 Token 摘要为空")
	assert.Empty(t, ghostRow.ProjectName)
	assert.True(t, ghostRow.ContentAvailable, "正文还在，只是会话被清理")
}
