package auth_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/services"
)

func TestChangePassword_RevokesOtherSessions(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	phone := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "phone/1")
	desktop := mustLoginAs(t, h, "u@example.com", "pw-12345678", "5.6.7.8", "desktop/1")
	phoneSid := sessionIDOf(t, h, phone.AccessToken)

	// 手机改密码：电脑的登录全部下线，手机保留。
	ctxIP := contextx.WithIP(context.Background(), "1.2.3.4")
	require.NoError(t, h.Svc.ChangePassword(ctxIP, phone.User.ID, phoneSid, "pw-12345678", "new-password-9"))

	_, _, err := h.Svc.Authenticate(context.Background(), desktop.AccessToken)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)
	_, _, err = h.Svc.Authenticate(context.Background(), phone.AccessToken)
	require.NoError(t, err, "当前登录保留")

	// 电脑那条带 password_changed 原因吊销。
	revoked := sessionByRefresh(t, h, desktop.RefreshToken)
	require.NotNil(t, revoked.RevokedAt)
	assert.Equal(t, model.SessionRevokePasswordChange, revoked.RevokeReason)

	// 旧口令进不来，新口令能登录。
	_, err = loginAs(t, h, "u@example.com", "pw-12345678", "7.7.7.7", "tablet/1")
	var le *services.Error
	require.ErrorAs(t, err, &le)
	assert.Equal(t, model.CodeInvalidCredentials, le.Code)
	mustLoginAs(t, h, "u@example.com", "new-password-9", "7.7.7.7", "tablet/1")

	// 审计：auth.password_changed。
	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditAuthPasswordChanged).First(&audit).Error)
	assert.Equal(t, phone.User.ID, audit.UserID)
}

func TestChangePassword_WrongCurrentPassword(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	issued := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/1")
	sid := sessionIDOf(t, h, issued.AccessToken)

	err := h.Svc.ChangePassword(context.Background(), issued.User.ID, sid, "wrong-password", "new-password-9")
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 400, e.Status)
	assert.Equal(t, model.CodeValidationFailed, e.Code)
	for _, issue := range e.Details {
		if issue.Field == "current_password" {
			assert.Equal(t, "mismatch", issue.Rule)
			return
		}
	}
	t.Fatalf("details 里没有 current_password: %v", e.Details)
}

func TestChangePassword_WeakNewPassword(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	issued := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/1")
	sid := sessionIDOf(t, h, issued.AccessToken)

	err := h.Svc.ChangePassword(context.Background(), issued.User.ID, sid, "pw-12345678", "short")
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 400, e.Status)
	require.NotEmpty(t, e.Details)
	assert.Equal(t, "new_password", e.Details[0].Field, "字段名与本接口的请求体一致")
}
