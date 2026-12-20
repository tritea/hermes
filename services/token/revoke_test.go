package token_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

func TestRevoke_SetsRevokedAndAudits(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "u@example.com", "user", model.UserStatusActive, nil)
	plain, tok := h.mustCreate(t, uid, "笔记本")

	require.NoError(t, h.Svc.Revoke(ctxIP(), uid, tok.ID))

	var row model.APIToken
	require.NoError(t, h.DB.Where("id = ?", tok.ID).First(&row).Error)
	require.NotNil(t, row.RevokedAt)
	assert.True(t, row.RevokedAt.Equal(h.Clock.Now()))
	assert.Nil(t, row.ExpiresAt)

	// 审计 token.revoked。
	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditTokenRevoked).First(&audit).Error)
	assert.Equal(t, uid, audit.UserID)
	assert.Equal(t, tok.ID, audit.TargetID)
	assert.Equal(t, "api_token", audit.TargetType)
	assert.Equal(t, "1.2.3.4", audit.IP)

	// 列表里它还在，带吊销时间。
	items, err := h.Svc.List(ctxIP(), uid)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.NotNil(t, items[0].RevokedAt)

	// 撤销后明文立即失效：hook 鉴权按 401 拒绝。
	_, verr := h.Svc.VerifyHookToken(ctxIP(), plain)
	require.Error(t, verr)
	require.Equal(t, 401, statusOf(t, verr))
}

// TestRevoke_NotifiesOnRevoked 票 68 审查第 7 条：成功撤销后回调登记方
// （装配层用它清理该令牌的可续开扫描快照）；撤销失败不回调。
func TestRevoke_NotifiesOnRevoked(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "u@example.com", "user", model.UserStatusActive, nil)
	other := h.seedUser(t, "other@example.com", "user", model.UserStatusActive, nil)
	_, tok := h.mustCreate(t, uid, "笔记本")
	var got []string
	h.OnRevoked = func(tokenID string) { got = append(got, tokenID) }

	// 别人的 Token 撤销失败：不回调。
	err := h.Svc.Revoke(ctxIP(), other, tok.ID)
	require.Equal(t, 404, statusOf(t, err))
	assert.Empty(t, got)

	require.NoError(t, h.Svc.Revoke(ctxIP(), uid, tok.ID))
	assert.Equal(t, []string{tok.ID}, got, "撤销成功后回调一次")
}

func TestRevoke_UnknownOrForeignIs404(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "u@example.com", "user", model.UserStatusActive, nil)
	other := h.seedUser(t, "other@example.com", "user", model.UserStatusActive, nil)
	_, tok := h.mustCreate(t, uid, "笔记本")

	// 不存在的 ID。
	err := h.Svc.Revoke(ctxIP(), uid, "00000000-0000-0000-0000-000000000000")
	require.Equal(t, 404, statusOf(t, err))
	assert.Equal(t, model.CodeNotFound, codeOf(t, err))

	// 别人的 Token：按 404，不泄露它是否存在（api.md 第 1 节）。
	err = h.Svc.Revoke(ctxIP(), other, tok.ID)
	require.Equal(t, 404, statusOf(t, err))

	// 已吊销的再撤销一次：也按 404（本工单口径，见 revoke.go 的文档）。
	require.NoError(t, h.Svc.Revoke(ctxIP(), uid, tok.ID))
	err = h.Svc.Revoke(ctxIP(), uid, tok.ID)
	require.Equal(t, 404, statusOf(t, err))

	// 没有额外的审计：token.revoked 只有一行（第二次撤销没写）。
	var count int64
	require.NoError(t, h.DB.Model(&model.AuditEntry{}).
		Where("action = ?", model.AuditTokenRevoked).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}
