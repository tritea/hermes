package admin_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/services"
	servicesadmin "git.podcode.net/podcode/hermes/services/admin"
)

// svcErr 断言 err 是 *services.Error 并返回它。
func svcErr(t *testing.T, err error) *services.Error {
	t.Helper()
	require.Error(t, err)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	return e
}

// intPtr 构造 int 指针。
func intPtr(v int) *int { return &v }

// setVal 构造落值的三态。
func setVal(v int) *servicesadmin.QuotaValue {
	return &servicesadmin.QuotaValue{Set: true, Value: v}
}

// clearVal 构造清空的三态。
func clearVal() *servicesadmin.QuotaValue {
	return &servicesadmin.QuotaValue{Clear: true}
}

// TestSetUserStatus_DisableSelfRejected 不能停用自己（ADR-0005）。
func TestSetUserStatus_DisableSelfRejected(t *testing.T) {
	h := start(t)
	admin := h.seedUser(t, "root@example.com", model.UserRoleAdmin, model.UserStatusActive)

	_, err := h.Svc.SetUserStatus(context.Background(), admin, admin,
		servicesadmin.SetStatusInput{Status: model.UserStatusDisabled, Via: "http"})
	e := svcErr(t, err)
	assert.Equal(t, 409, e.Status)
	assert.Equal(t, model.CodeConflict, e.Code)
	assert.Contains(t, e.Message, "不能停用自己")

	var audits int64
	require.NoError(t, h.DB.Model(&model.AuditEntry{}).Count(&audits).Error)
	assert.Zero(t, audits, "被拒绝的操作不写审计")
}

// TestSetUserStatus_LastAdminRejected 不能停用最后一个 active 管理员
// （命令行没有操作者：operatorID 为空，守卫照常）。
func TestSetUserStatus_LastAdminRejected(t *testing.T) {
	h := start(t)
	root := h.seedUser(t, "root@example.com", model.UserRoleAdmin, model.UserStatusActive)
	other := h.seedUser(t, "second@example.com", model.UserRoleAdmin, model.UserStatusActive)

	// 两个管理员时可以停用其中一个。
	_, err := h.Svc.SetUserStatus(context.Background(), root, other,
		servicesadmin.SetStatusInput{Status: model.UserStatusDisabled, Via: "http"})
	require.NoError(t, err)

	// 剩最后一个（operatorID 为空表示命令行）：拒绝。
	_, err = h.Svc.SetUserStatus(context.Background(), "", root,
		servicesadmin.SetStatusInput{Status: model.UserStatusDisabled, Via: "cli"})
	e := svcErr(t, err)
	assert.Equal(t, 409, e.Status)
	assert.Equal(t, model.CodeConflict, e.Code)
	assert.Contains(t, e.Message, "最后一个")
}

// TestSetUserStatus_DisableCascade 停用级联：登录全部下线、Token 全部
// 吊销、挂起收尾被触发，审计 user.disabled 记操作者（system-design 2.4）。
func TestSetUserStatus_DisableCascade(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	admin := h.seedUser(t, "root@example.com", model.UserRoleAdmin, model.UserStatusActive)
	target := h.seedUser(t, "u@example.com", model.UserRoleUser, model.UserStatusActive)
	loginID := h.seedLogin(t, target)
	tokenID := h.seedToken(t, target)

	view, err := h.Svc.SetUserStatus(ctx, admin, target,
		servicesadmin.SetStatusInput{Status: model.UserStatusDisabled, Via: "http"})
	require.NoError(t, err)
	assert.Equal(t, model.UserStatusDisabled, view.Status)

	var login model.LoginSession
	require.NoError(t, h.DB.Where("id = ?", loginID).First(&login).Error)
	require.NotNil(t, login.RevokedAt, "停用后登录全部下线")
	assert.Equal(t, model.SessionRevokeUserDisabled, login.RevokeReason)

	var tok model.APIToken
	require.NoError(t, h.DB.Where("id = ?", tokenID).First(&tok).Error)
	require.NotNil(t, tok.RevokedAt, "停用后 API Token 全部吊销")

	assert.Equal(t, []string{target}, h.Sheds.userIDs, "挂起收尾要被触发")

	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditUserDisabled).First(&audit).Error)
	assert.Equal(t, admin, audit.UserID, "操作者记管理员")
	assert.Equal(t, model.AuditTargetUser, audit.TargetType)
	assert.Equal(t, target, audit.TargetID)
}

// TestSetUserStatus_EnableAudits 启用只改状态并写 user.enabled；
// 挂起收尾不触发。
func TestSetUserStatus_EnableAudits(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	admin := h.seedUser(t, "root@example.com", model.UserRoleAdmin, model.UserStatusActive)
	target := h.seedUser(t, "u@example.com", model.UserRoleUser, model.UserStatusDisabled)

	view, err := h.Svc.SetUserStatus(ctx, admin, target,
		servicesadmin.SetStatusInput{Status: model.UserStatusActive, Via: "http"})
	require.NoError(t, err)
	assert.Equal(t, model.UserStatusActive, view.Status)

	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditUserEnabled).First(&audit).Error)
	assert.Equal(t, admin, audit.UserID)

	assert.Empty(t, h.Sheds.userIDs, "启用不做挂起收尾")
}

// TestSetUserStatus_Idempotent 幂等：已是目标状态就不改库不审计。
func TestSetUserStatus_Idempotent(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	admin := h.seedUser(t, "root@example.com", model.UserRoleAdmin, model.UserStatusActive)
	target := h.seedUser(t, "u@example.com", model.UserRoleUser, model.UserStatusActive)

	_, err := h.Svc.SetUserStatus(ctx, admin, target,
		servicesadmin.SetStatusInput{Status: model.UserStatusActive, Via: "http"})
	require.NoError(t, err)

	var audits int64
	require.NoError(t, h.DB.Model(&model.AuditEntry{}).Count(&audits).Error)
	assert.Zero(t, audits, "幂等路径不写审计")
	assert.Empty(t, h.Sheds.userIDs)
}

// TestSetUserStatus_ValidationAndNotFound 状态词汇与未知用户。
func TestSetUserStatus_ValidationAndNotFound(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	admin := h.seedUser(t, "root@example.com", model.UserRoleAdmin, model.UserStatusActive)

	_, err := h.Svc.SetUserStatus(ctx, admin, admin,
		servicesadmin.SetStatusInput{Status: model.UserStatusPending, Via: "http"})
	e := svcErr(t, err)
	assert.Equal(t, 400, e.Status)
	assert.Equal(t, model.CodeValidationFailed, e.Code)

	_, err = h.Svc.SetUserStatus(ctx, admin, "00000000-0000-0000-0000-000000000000",
		servicesadmin.SetStatusInput{Status: model.UserStatusDisabled, Via: "http"})
	assert.Equal(t, 404, svcErr(t, err).Status)
}

// contextxWithIP 带客户端地址的 context：重置邮件审计的 IP 取它。
func contextxWithIP() context.Context {
	return contextx.WithIP(context.Background(), "203.0.113.9")
}
