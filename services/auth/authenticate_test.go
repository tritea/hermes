package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

func TestAuthenticate_HappyPath(t *testing.T) {
	h := start(t)
	id := h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	issued := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/1")

	user, sessionID, err := h.Svc.Authenticate(context.Background(), issued.AccessToken)
	require.NoError(t, err)
	assert.Equal(t, id, user.ID)
	assert.Equal(t, model.UserStatusActive, user.Status)
	assert.NotEmpty(t, sessionID, "返回所属登录 ID")
}

func TestAuthenticate_RejectsEveryInvalidShape(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	issued := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/1")

	cases := []struct {
		name  string
		token string
	}{
		{"garbage", "not-a-jwt"},
		{"empty", ""},
		{"api-token-prefix", "hermes_abc_DEF123"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := h.Svc.Authenticate(context.Background(), tc.token)
			var e *services.Error
			require.ErrorAs(t, err, &e)
			assert.Equal(t, 401, e.Status)
			assert.Equal(t, model.CodeUnauthorized, e.Code)
		})
	}

	// 过期的 access token：推进时钟越过 2 小时有效期。
	h.Clock.Advance(3 * time.Hour)
	_, _, err := h.Svc.Authenticate(context.Background(), issued.AccessToken)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)
}

func TestAuthenticate_RejectsRevokedSession(t *testing.T) {
	h := start(t)
	id := h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	issued := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/1")

	// 直接在库里吊销所属登录：access token 立即失效。
	require.NoError(t, h.DB.Model(&model.LoginSession{}).
		Where("user_id = ?", id).
		Updates(map[string]any{"revoked_at": h.Clock.Now(), "revoke_reason": model.SessionRevokeRevoked}).Error)

	_, _, err := h.Svc.Authenticate(context.Background(), issued.AccessToken)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)
	assert.Equal(t, model.CodeUnauthorized, e.Code)
}

func TestAuthenticate_RejectsDisabledUser(t *testing.T) {
	h := start(t)
	id := h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	issued := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/1")

	require.NoError(t, h.Users.SetUserStatusByID(context.Background(), id, model.UserStatusDisabled, h.Clock.Now()))
	_, _, err := h.Svc.Authenticate(context.Background(), issued.AccessToken)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)
}

func TestAuthenticate_RejectsExpiredLoginWindow(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	issued := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/1")

	// refresh 窗口（30 天）走完：即便 access token 本身没过期，所属登录过期就拒绝。
	h.Clock.Advance(720 * time.Hour)
	_, _, err := h.Svc.Authenticate(context.Background(), issued.AccessToken)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)
}
