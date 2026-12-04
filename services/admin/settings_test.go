package admin_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	servicesadmin "git.podcode.net/podcode/hermes/services/admin"
)

// TestSettings_RegistrationMode 开关读写与校验：invite 保留不可设；
// 审计 admin.registration_mode_changed；闸门与设置同源。
func TestSettings_RegistrationMode(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	admin := h.seedUser(t, "root@example.com", model.UserRoleAdmin, model.UserStatusActive)

	// 没有播种行：按 closed（宁可多关不可多开）。
	view, err := h.Svc.GetSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, model.RegistrationModeClosed, view.RegistrationMode)

	// 设为 open：读回一致，闸门打开。
	view, err = h.Svc.SetSettings(ctx, admin, servicesadmin.SetSettingsInput{
		RegistrationMode: model.RegistrationModeOpen})
	require.NoError(t, err)
	assert.Equal(t, model.RegistrationModeOpen, view.RegistrationMode)

	view, err = h.Svc.GetSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, model.RegistrationModeOpen, view.RegistrationMode)

	open, err := h.Svc.RegistrationOpen(ctx)
	require.NoError(t, err)
	assert.True(t, open)

	// closed：闸门关闭。
	_, err = h.Svc.SetSettings(ctx, admin, servicesadmin.SetSettingsInput{
		RegistrationMode: model.RegistrationModeClosed})
	require.NoError(t, err)
	open, err = h.Svc.RegistrationOpen(ctx)
	require.NoError(t, err)
	assert.False(t, open)

	// invite 为以后的版本保留：400 validation_failed。
	_, err = h.Svc.SetSettings(ctx, admin, servicesadmin.SetSettingsInput{
		RegistrationMode: model.RegistrationModeInvite})
	e := svcErr(t, err)
	assert.Equal(t, 400, e.Status)
	assert.Equal(t, model.CodeValidationFailed, e.Code)

	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditAdminRegistrationModeChanged).First(&audit).Error)
	assert.Equal(t, admin, audit.UserID)
	assert.Equal(t, model.AuditTargetSystemSetting, audit.TargetType)
	assert.Equal(t, model.SystemSettingKeyRegistrationMode, audit.TargetID)
}

// TestSendResetEmail 重置邮件发给用户本人（ADR-0005：管理员不经手令牌）。
func TestSendResetEmail(t *testing.T) {
	h := start(t)
	ctx := contextxWithIP()
	admin := h.seedUser(t, "root@example.com", model.UserRoleAdmin, model.UserStatusActive)
	target := h.seedUser(t, "u@example.com", model.UserRoleUser, model.UserStatusActive)

	require.NoError(t, h.Svc.SendResetEmail(ctx, admin, target))

	// 邮件收件人是用户本人；正文里的重置链接带令牌片段。
	require.Len(t, h.Mail.Sent(), 1)
	sent := h.Mail.Sent()[0]
	assert.Equal(t, "u@example.com", sent.To)
	assert.NotContains(t, sent.Body, "root@example.com", "邮件不发给管理员")

	// 一次性令牌行落库；审计记录操作者与目标。
	var resets int64
	require.NoError(t, h.DB.Model(&model.PasswordReset{}).Where("user_id = ?", target).Count(&resets).Error)
	assert.Equal(t, int64(1), resets)

	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditAdminResetEmailSent).First(&audit).Error)
	assert.Equal(t, admin, audit.UserID)
	assert.Equal(t, target, audit.TargetID)
}

// TestSendResetEmail_DisabledTarget 停用用户不发重置信（找回流程的
// 恒定回应），审计也不写。
func TestSendResetEmail_DisabledTarget(t *testing.T) {
	h := start(t)
	ctx := contextxWithIP()
	admin := h.seedUser(t, "root@example.com", model.UserRoleAdmin, model.UserStatusActive)
	target := h.seedUser(t, "u@example.com", model.UserRoleUser, model.UserStatusDisabled)

	require.NoError(t, h.Svc.SendResetEmail(ctx, admin, target))
	assert.Empty(t, h.Mail.Sent(), "停用用户不发重置信")

	var audits int64
	require.NoError(t, h.DB.Model(&model.AuditEntry{}).
		Where("action = ?", model.AuditAdminResetEmailSent).Count(&audits).Error)
	assert.Zero(t, audits)
}

// TestSendResetEmail_UnknownTarget 未知用户 404。
func TestSendResetEmail_UnknownTarget(t *testing.T) {
	h := start(t)
	ctx := contextxWithIP()
	admin := h.seedUser(t, "root@example.com", model.UserRoleAdmin, model.UserStatusActive)

	err := h.Svc.SendResetEmail(ctx, admin, "00000000-0000-0000-0000-000000000000")
	assert.Equal(t, 404, svcErr(t, err).Status)
}

// TestListUsersAndStats 列表过滤与分页、汇总统计。
func TestListUsersAndStats(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	a := h.seedUser(t, "alice@example.com", model.UserRoleAdmin, model.UserStatusActive)
	h.seedUser(t, "bob@example.com", model.UserRoleUser, model.UserStatusActive)
	h.seedUser(t, "carol@example.com", model.UserRoleUser, model.UserStatusDisabled)

	// 全部：3 个。
	items, total, err := h.Svc.ListUsers(ctx, servicesadmin.ListUsersInput{})
	require.NoError(t, err)
	assert.Equal(t, int64(3), total)
	require.Len(t, items, 3)

	// q 过滤。
	items, total, err = h.Svc.ListUsers(ctx, servicesadmin.ListUsersInput{Q: "bob"})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, items, 1)
	assert.Equal(t, "bob@example.com", items[0].Email)

	// status 过滤。
	items, total, err = h.Svc.ListUsers(ctx, servicesadmin.ListUsersInput{Status: model.UserStatusDisabled})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	assert.Equal(t, "carol@example.com", items[0].Email)

	// 分页。
	items, total, err = h.Svc.ListUsers(ctx, servicesadmin.ListUsersInput{Page: 2, Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, int64(3), total)
	require.Len(t, items, 1)

	// 非法 status：400。
	_, _, err = h.Svc.ListUsers(ctx, servicesadmin.ListUsersInput{Status: "banned"})
	assert.Equal(t, 400, svcErr(t, err).Status)

	// last_login_at：没登录过是 NULL。
	bobItems, _, err := h.Svc.ListUsers(ctx, servicesadmin.ListUsersInput{Q: "bob"})
	require.NoError(t, err)
	assert.Nil(t, bobItems[0].LastLoginAt)

	// 统计：3 个用户；请求数与挂起数播种一条 pending 请求验证。
	now := h.Clock.Now()
	req := &model.Request{
		ID: newID(), UserID: a, ClaudeSessionID: "sess-x",
		Kind: model.RequestKindPermission, Status: model.RequestStatusPending,
		HookEvent: model.HookEventPermissionRequest, CreatedAt: now,
	}
	require.NoError(t, h.DB.Create(req).Error)

	stats, err := h.Svc.GetStats(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(3), stats.TotalUsers)
	assert.Equal(t, int64(1), stats.TotalRequests)
	assert.Equal(t, int64(1), stats.PendingHolds)
}
