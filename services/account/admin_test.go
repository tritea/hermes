package account_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

func TestCreateVerifiedUser_ActiveAndVerified(t *testing.T) {
	h := start(t)
	user, err := h.Svc.CreateVerifiedUser(context.Background(), "Root@Example.Com", "pw-12345678", "admin")
	require.NoError(t, err)
	assert.Equal(t, model.UserRoleAdmin, user.Role)
	assert.Equal(t, model.UserStatusActive, user.Status)
	require.NotNil(t, user.EmailVerifiedAt, "CLI 创建的用户直接已验证")
	assert.Equal(t, "root@example.com", user.Email, "邮箱归一化")

	var settings model.UserSettings
	require.NoError(t, h.DB.Where("user_id = ?", user.ID).First(&settings).Error, "同时创建默认设置")
}

func TestCreateVerifiedUser_RejectsBadInput(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	cases := []struct {
		name      string
		email     string
		password  string
		role      string
		wantField string
		wantRule  string
	}{
		{"bad role", "u@example.com", "pw-12345678", "owner", "role", "oneof"},
		{"bad email", "nope", "pw-12345678", "admin", "email", "email"},
		{"short password", "u@example.com", "short", "admin", "password", "min"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.Svc.CreateVerifiedUser(ctx, tc.email, tc.password, tc.role)
			requireValidation(t, err, tc.wantField, tc.wantRule)
		})
	}

	// 重复邮箱：409 conflict。
	_, err := h.Svc.CreateVerifiedUser(ctx, "u@example.com", "pw-12345678", "admin")
	require.NoError(t, err)
	_, err = h.Svc.CreateVerifiedUser(ctx, "u@example.com", "pw-12345678", "admin")
	assert.Equal(t, 409, statusOf(t, err))
}

// SetUserStatus 的用例随票 14 迁到 services/admin（同一份业务规则，
// 约束与级联的用例在那里）。

func TestListUsers_ReturnsAll(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	bootstrap(t, h, "root@example.com")
	_, err := h.Svc.CreateVerifiedUser(ctx, "u@example.com", "pw-12345678", "user")
	require.NoError(t, err)
	users, err := h.Svc.ListUsers(ctx)
	require.NoError(t, err)
	assert.Len(t, users, 2)
}
