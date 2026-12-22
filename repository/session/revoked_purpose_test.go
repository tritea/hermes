// 撤销/过期的接入码在"用途判定"里视为不存在（票 68 收尾审查）：详情的
// interject 块降级 enabled=false，插话接口按 409"没装 hook"处理。
package session_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// TestTokenPurposeByID_ExcludesRevokedAndExpired 撤销或过期的接入码：
// TokenPurposeByID 返回空串（调用方按"接入码不存在"处理）。
func TestTokenPurposeByID_ExcludesRevokedAndExpired(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	now := h.Clock.Now()
	tokRevoked := h.mkConversationToken(t, h.UserID, model.APITokenPurposeHooks)
	tokExpired := h.mkConversationToken(t, h.UserID, model.APITokenPurposeHooks)
	tokActive := h.mkConversationToken(t, h.UserID, model.APITokenPurposeHooks)
	tokRevokedAgent := h.mkConversationToken(t, h.UserID, model.APITokenPurposeAgent)

	require.NoError(t, h.DB.Model(&model.APIToken{}).Where("id = ?", tokRevoked).
		Update("revoked_at", now).Error)
	require.NoError(t, h.DB.Model(&model.APIToken{}).Where("id = ?", tokExpired).
		Update("expires_at", now.Add(-time.Minute)).Error)
	require.NoError(t, h.DB.Model(&model.APIToken{}).Where("id = ?", tokRevokedAgent).
		Update("revoked_at", now).Error)

	// 撤销的 hooks 接入码：用途为空串。
	purpose, err := h.Store.TokenPurposeByID(ctx, h.UserID, tokRevoked)
	require.NoError(t, err)
	assert.Empty(t, purpose, "已撤销的接入码用途为空串")

	// 过期的 hooks 接入码：用途为空串。
	purpose, err = h.Store.TokenPurposeByID(ctx, h.UserID, tokExpired)
	require.NoError(t, err)
	assert.Empty(t, purpose, "已过期的接入码用途为空串")

	// 有效的 hooks 接入码：用途 hooks。
	purpose, err = h.Store.TokenPurposeByID(ctx, h.UserID, tokActive)
	require.NoError(t, err)
	assert.Equal(t, model.APITokenPurposeHooks, purpose)

	// 撤销的 agent 接入码：用途也为空串。
	purpose, err = h.Store.TokenPurposeByID(ctx, h.UserID, tokRevokedAgent)
	require.NoError(t, err)
	assert.Empty(t, purpose, "已撤销的 agent 接入码用途为空串")

	// GetClaudeSessionViewByID 的 tokenMetaOf 同一语义：撤销后 TokenPurpose 空。
	local := h.seedConversationRow(t, model.ClaudeSession{
		ID: "local-revoked", UserID: h.UserID, APITokenID: tokRevoked,
		SessionKey: "k-revoked", CWD: "/work/demo",
	})
	view, err := h.Store.GetClaudeSessionViewByID(ctx, h.UserID, local.ID)
	require.NoError(t, err)
	assert.Empty(t, view.TokenPurpose, "撤销的接入码在视图里用途为空串")
	assert.Empty(t, view.TokenName, "撤销的接入码名字也为空串")

	// 有效接入码的名字与用途照常。
	active := h.seedConversationRow(t, model.ClaudeSession{
		ID: "local-active", UserID: h.UserID, APITokenID: tokActive,
		SessionKey: "k-active", CWD: "/work/demo",
	})
	view, err = h.Store.GetClaudeSessionViewByID(ctx, h.UserID, active.ID)
	require.NoError(t, err)
	assert.Equal(t, model.APITokenPurposeHooks, view.TokenPurpose)
	assert.NotEmpty(t, view.TokenName)
}

// TestListHookRowsBySessionKey_ExcludesRevokedAndExpired 票 71 端到端重验：
// 插话按会话键解析本机行时，已撤销或已过期的 hooks 接入码的行不算
// “仍有有效 hooks 接入码的本机行”（返回空）；有效的照常返回。
func TestListHookRowsBySessionKey_ExcludesRevokedAndExpired(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	now := h.Clock.Now()
	revokedTok := h.mkConversationToken(t, h.UserID, model.APITokenPurposeHooks)
	expiredTok := h.mkConversationToken(t, h.UserID, model.APITokenPurposeHooks)
	activeTok := h.mkConversationToken(t, h.UserID, model.APITokenPurposeHooks)
	require.NoError(t, h.DB.Model(&model.APIToken{}).Where("id = ?", revokedTok).
		Update("revoked_at", now).Error)
	require.NoError(t, h.DB.Model(&model.APIToken{}).Where("id = ?", expiredTok).
		Update("expires_at", now.Add(-time.Minute)).Error)

	const key = "hook-key-revoked-check"
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "row-revoked", UserID: h.UserID, APITokenID: revokedTok, SessionKey: key,
		CWD: "/work/demo", LastEventAt: &now,
	})
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "row-expired", UserID: h.UserID, APITokenID: expiredTok, SessionKey: key,
		CWD: "/work/demo", LastEventAt: &now,
	})
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "row-active", UserID: h.UserID, APITokenID: activeTok, SessionKey: key,
		CWD: "/work/demo", LastEventAt: &now,
	})

	rows, err := h.Store.ListHookRowsBySessionKey(ctx, h.UserID, key)
	require.NoError(t, err)
	require.Len(t, rows, 1, "只回仍有效的 hooks 接入码的行")
	assert.Equal(t, "row-active", rows[0].ID)

	// 只有一个已撤销接入码的行：按会话键查不到任何本机行（等同没装 hook）。
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "row-revoked-only", UserID: h.UserID, APITokenID: revokedTok,
		SessionKey: "hook-key-revoked-only", CWD: "/work/demo", LastEventAt: &now,
	})
	rows, err = h.Store.ListHookRowsBySessionKey(ctx, h.UserID, "hook-key-revoked-only")
	require.NoError(t, err)
	assert.Empty(t, rows)
}
