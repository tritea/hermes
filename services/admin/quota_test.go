package admin_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	servicesadmin "git.podcode.net/podcode/hermes/services/admin"
)

// TestPatchQuota_SetAndClear 落值与清空都生效，审计 admin.quota_changed。
func TestPatchQuota_SetAndClear(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	admin := h.seedUser(t, "root@example.com", model.UserRoleAdmin, model.UserStatusActive)
	target := h.seedUser(t, "u@example.com", model.UserRoleUser, model.UserStatusActive)

	view, err := h.Svc.PatchQuota(ctx, admin, target, servicesadmin.PatchQuotaInput{
		MaxTokens: setVal(5),
		MaxHolds:  setVal(10),
	})
	require.NoError(t, err)
	require.NotNil(t, view.QuotaMaxTokens)
	assert.Equal(t, 5, *view.QuotaMaxTokens)
	require.NotNil(t, view.QuotaMaxHolds)
	assert.Equal(t, 10, *view.QuotaMaxHolds)

	// 生效面：token 域的额度读取走 users.quota_max_tokens（票 06 的语义）。
	var row model.User
	require.NoError(t, h.DB.Where("id = ?", target).First(&row).Error)
	require.NotNil(t, row.QuotaMaxTokens)
	assert.Equal(t, 5, *row.QuotaMaxTokens)

	// 清空：跟全局默认（NULL）。
	view, err = h.Svc.PatchQuota(ctx, admin, target, servicesadmin.PatchQuotaInput{
		MaxHolds: clearVal(),
	})
	require.NoError(t, err)
	assert.Nil(t, view.QuotaMaxHolds, "清空后跟全局默认")

	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditAdminQuotaChanged).First(&audit).Error)
	assert.Equal(t, admin, audit.UserID)
	assert.Equal(t, model.AuditTargetUser, audit.TargetType)
	assert.Equal(t, target, audit.TargetID)
}

// TestPatchQuota_Validation 范围校验与空输入：只能下调，0 合法。
func TestPatchQuota_Validation(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	admin := h.seedUser(t, "root@example.com", model.UserRoleAdmin, model.UserStatusActive)
	target := h.seedUser(t, "u@example.com", model.UserRoleUser, model.UserStatusActive)

	// 超过部署默认值：400 range。
	e := svcErr(t, mustQuota(t, h, ctx, admin, target, setVal(21), nil))
	assert.Equal(t, 400, e.Status)
	require.Len(t, e.Details, 1)
	assert.Equal(t, "max_tokens", e.Details[0].Field)

	e = svcErr(t, mustQuota(t, h, ctx, admin, target, nil, setVal(31)))
	assert.Equal(t, 400, e.Status)

	// 负值：400。
	e = svcErr(t, mustQuota(t, h, ctx, admin, target, setVal(-1), nil))
	assert.Equal(t, 400, e.Status)

	// 空输入：400。
	e = svcErr(t, mustQuota(t, h, ctx, admin, target, nil, nil))
	assert.Equal(t, 400, e.Status)

	// 边界合法：0 与上界。
	_, err := h.Svc.PatchQuota(ctx, admin, target, servicesadmin.PatchQuotaInput{
		MaxTokens: setVal(0), MaxHolds: setVal(0),
	})
	require.NoError(t, err)

	var audits int64
	require.NoError(t, h.DB.Model(&model.AuditEntry{}).
		Where("action = ?", model.AuditAdminQuotaChanged).Count(&audits).Error)
	assert.Equal(t, int64(1), audits, "非法输入不落审计（只有最后一次合法调整）")
}

// mustQuota 调 PatchQuota 并返回错误（测试表格用）。
func mustQuota(t *testing.T, h *harness, ctx context.Context, admin, target string,
	tokens, holds *servicesadmin.QuotaValue) error {
	t.Helper()
	_, err := h.Svc.PatchQuota(ctx, admin, target, servicesadmin.PatchQuotaInput{
		MaxTokens: tokens, MaxHolds: holds,
	})
	return err
}
