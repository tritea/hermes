package auth_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

func TestCurrentUser_ReturnsUserAndSettings(t *testing.T) {
	h := start(t)
	id := h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)

	user, settings, err := h.Svc.CurrentUser(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, id, user.ID)
	assert.Equal(t, "u@example.com", user.Email)
	assert.Equal(t, "zh-CN", settings.Locale, "me 与登录回应共用同一个用户视图来源")

	// 查不到的属主：401 unauthorized（中间件之后不会发生，兜底防御）。
	_, _, err = h.Svc.CurrentUser(context.Background(), "00000000-0000-0000-0000-000000000000")
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)
}
