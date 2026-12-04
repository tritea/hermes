package auth_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/jwtauth"
	"git.podcode.net/podcode/hermes/services"
)

func TestLogout_RevokesExactlyOneSession(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	phone := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "phone/1")
	desktop := mustLoginAs(t, h, "u@example.com", "pw-12345678", "5.6.7.8", "desktop/1")

	// 退出手机：只吊销这一条登录。
	require.NoError(t, h.Svc.Logout(context.Background(), phone.RefreshToken))

	// 手机的 access token 立即失效，电脑不受影响。
	_, _, err := h.Svc.Authenticate(context.Background(), phone.AccessToken)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)
	_, _, err = h.Svc.Authenticate(context.Background(), desktop.AccessToken)
	require.NoError(t, err)

	// 手机那条带 logout 原因吊销；审计 auth.logout。
	// åéè¡æ refresh æ£åå®ä½ï¼sid åªå¨ JWT claims éï¼ã
	revoked := sessionByRefresh(t, h, phone.RefreshToken)
	require.NotNil(t, revoked.RevokedAt)
	assert.Equal(t, model.SessionRevokeLogout, revoked.RevokeReason)
	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditAuthLogout).First(&audit).Error)
	assert.Equal(t, phone.User.ID, audit.UserID)
}

// sessionByRefresh æååºç refresh token å®ä½ç»å½è¡ã
func sessionByRefresh(t *testing.T, h *harness, refreshToken string) model.LoginSession {
	t.Helper()
	var row model.LoginSession
	require.NoError(t, h.DB.Where("refresh_hash = ?", crypto.HashToken(refreshToken)).First(&row).Error)
	return row
}

func TestSessions_ListAndRevoke(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	phone := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "phone/1")
	desktop := mustLoginAs(t, h, "u@example.com", "pw-12345678", "5.6.7.8", "desktop/1")

	// 列表：两条登录，is_current 标出调用方正在用的这一条。
	phoneList, err := h.Svc.ListSessions(context.Background(), phone.User.ID, sessionIDOf(t, h, phone.AccessToken))
	require.NoError(t, err)
	require.Len(t, phoneList, 2)
	byUA := func(items []model.SessionSummary, ua string) model.SessionSummary {
		for _, it := range items {
			if it.UserAgent == ua {
				return it
			}
		}
		return model.SessionSummary{}
	}
	phoneItem := byUA(phoneList, "phone/1")
	desktopItem := byUA(phoneList, "desktop/1")
	require.NotEmpty(t, phoneItem.ID)
	require.NotEmpty(t, desktopItem.ID)
	assert.True(t, phoneItem.IsCurrent, "phone 调用方视角标出自己")
	assert.False(t, desktopItem.IsCurrent)
	assert.Equal(t, "1.2.3.4", phoneItem.IP)
	assert.Equal(t, "5.6.7.8", desktopItem.IP)

	// 下线电脑那条：目标登录的 access token 立即失效，手机不受影响。
	ctxIP := contextx.WithIP(context.Background(), "1.2.3.4")
	require.NoError(t, h.Svc.RevokeSession(ctxIP, phone.User.ID, phoneItem.ID, desktopItem.ID))
	_, _, err = h.Svc.Authenticate(context.Background(), desktop.AccessToken)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)
	_, _, err = h.Svc.Authenticate(context.Background(), phone.AccessToken)
	require.NoError(t, err)
	revoked := sessionByRefresh(t, h, desktop.RefreshToken)
	require.NotNil(t, revoked.RevokedAt)
	assert.Equal(t, model.SessionRevokeRevoked, revoked.RevokeReason)

	// 审计：auth.session_revoked 带 session_id。
	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditAuthSessionRevoked).First(&audit).Error)
	assert.Equal(t, phone.User.ID, audit.UserID)
	assert.Equal(t, desktopItem.ID, audit.Meta["session_id"])

	// 再下线一次：按 404 处理（列表里已经没有它）。
	err = h.Svc.RevokeSession(ctxIP, phone.User.ID, phoneItem.ID, desktopItem.ID)
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 404, e.Status)

	// 下线当前登录：409 conflict，应走退出接口。
	err = h.Svc.RevokeSession(ctxIP, phone.User.ID, phoneItem.ID, phoneItem.ID)
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 409, e.Status)
	assert.Equal(t, model.CodeConflict, e.Code)
}

// sessionIDOf ä» access token éå sidï¼æµè¯å¸®æï¼ã
func sessionIDOf(t *testing.T, h *harness, accessToken string) string {
	t.Helper()
	claims, err := jwtauth.VerifyAccess([]byte(testSecret), accessToken, h.Clock.Now())
	require.NoError(t, err)
	return claims.SessionID
}
