// 设置接口的黑盒用例（票 13 验收，api.md 第 10 节）：默认值、部分更新、
// 逐项范围校验一次报全、空 patch 拒绝、settings.updated 审计、
// hermes_ 凭证 403。
package http_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// settingsOf 拉 GET /settings 的 data。
func settingsOf(t *testing.T, k *testkit.Kit) map[string]any {
	t.Helper()
	status, env := k.DoJSON("GET", "/api/v1/settings", k.Token, nil)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	var data map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &data))
	return data
}

func TestSettingsFlow_Defaults(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("settings-default@example.com", "password-123")
	s := settingsOf(t, k)
	assert.Equal(t, false, s["notify_email"])
	assert.Equal(t, false, s["notify_push"])
	assert.Equal(t, float64(30), s["notify_hourly_cap"])
	assert.Equal(t, float64(15), s["grace_seconds"])
	assert.Equal(t, float64(300), s["wait_seconds"])
	assert.NotContains(t, s, "presence_seconds", "presence_seconds 已随 ADR-0007 移除")
	assert.Equal(t, float64(60), s["followup_seconds"])
	assert.Equal(t, float64(72), s["instruction_ttl_hours"])
	assert.Equal(t, "zh-CN", s["locale"])
}

func TestSettingsFlow_PartialPatch(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("settings-patch@example.com", "password-123")
	status, env := k.DoJSON("PATCH", "/api/v1/settings", k.Token,
		map[string]any{"notify_email": true, "wait_seconds": 120})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	s := settingsOf(t, k)
	assert.Equal(t, true, s["notify_email"])
	assert.Equal(t, float64(120), s["wait_seconds"])
	assert.Equal(t, float64(30), s["notify_hourly_cap"], "未给出的字段不动")

	// 审计：settings.updated 一条，meta 带字段清单。
	var entries []model.AuditEntry
	require.NoError(t, k.DB.Where("action = ?", model.AuditSettingsUpdated).Find(&entries).Error)
	require.Len(t, entries, 1)
	fields, _ := entries[0].Meta["fields"].([]any)
	assert.Contains(t, fields, "notify_email")
	assert.Contains(t, fields, "wait_seconds")
}

// TestSettingsFlow_Templates 快捷文案模板（票 P2-04）：PATCH 整组替换、
// GET 返回数组，落库列是密文而不是明文 JSON。
func TestSettingsFlow_Templates(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("settings-templates@example.com", "password-123")
	status, env := k.DoJSON("PATCH", "/api/v1/settings", k.Token, map[string]any{
		"reject_templates":      []string{"先不要，改完样式再跑", "这条命令会删库"},
		"instruction_templates": []string{"把测试跑一遍"},
	})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)

	s := settingsOf(t, k)
	assert.Equal(t, []any{"先不要，改完样式再跑", "这条命令会删库"}, s["reject_templates"])
	assert.Equal(t, []any{"把测试跑一遍"}, s["instruction_templates"])

	// 加密存储：列上是密文，明文片段不出现在库里。
	var row struct {
		RejectTemplates []byte `gorm:"column:reject_templates"`
	}
	require.NoError(t, k.DB.Raw(`SELECT reject_templates FROM user_settings LIMIT 1`).Scan(&row).Error)
	require.NotEmpty(t, row.RejectTemplates)
	assert.False(t, bytes.Contains(row.RejectTemplates, []byte("先不要")), "拒绝模板不应以明文落库")

	// 空数组清空。
	status, env = k.DoJSON("PATCH", "/api/v1/settings", k.Token,
		map[string]any{"reject_templates": []string{}})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	assert.Equal(t, []any{}, settingsOf(t, k)["reject_templates"])
}

// TestSettingsFlow_TemplateValidation 模板条数与单条长度越界 400。
func TestSettingsFlow_TemplateValidation(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("settings-template-bad@example.com", "password-123")
	tooMany := make([]string, 11)
	for i := range tooMany {
		tooMany[i] = "ok"
	}
	status, env := k.DoJSON("PATCH", "/api/v1/settings", k.Token, map[string]any{
		"reject_templates": tooMany,
	})
	require.Equal(t, http.StatusBadRequest, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "validation_failed", env.Error.Code)
	require.Len(t, env.Error.Details, 1)
	assert.Equal(t, "reject_templates", env.Error.Details[0].Field)
}

func TestSettingsFlow_RangeValidationAllFields(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("settings-range@example.com", "password-123")
	status, env := k.DoJSON("PATCH", "/api/v1/settings", k.Token, map[string]any{
		"notify_hourly_cap":     201,
		"grace_seconds":         121,
		"wait_seconds":          9,
		"followup_seconds":      301,
		"instruction_ttl_hours": 0,
		"locale":                "fr-FR",
	})
	require.Equal(t, http.StatusBadRequest, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "validation_failed", env.Error.Code)
	require.Len(t, env.Error.Details, 6)
	fields := map[string]bool{}
	for _, d := range env.Error.Details {
		fields[d.Field] = true
	}
	for _, want := range []string{"notify_hourly_cap", "grace_seconds", "wait_seconds", "followup_seconds", "instruction_ttl_hours", "locale"} {
		assert.True(t, fields[want], "缺字段 %s: %+v", want, env.Error.Details)
	}
}

// TestSettingsFlow_PresenceRemoved PATCH 传 presence_seconds 一律 400，
// 不再静默忽略（ADR-0007）。
func TestSettingsFlow_PresenceRemoved(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("settings-presence@example.com", "password-123")
	status, env := k.DoJSON("PATCH", "/api/v1/settings", k.Token,
		map[string]any{"presence_seconds": 300, "wait_seconds": 120})
	require.Equal(t, http.StatusBadRequest, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "validation_failed", env.Error.Code)
	require.Len(t, env.Error.Details, 1)
	assert.Equal(t, "presence_seconds", env.Error.Details[0].Field)
}

func TestSettingsFlow_EmptyPatchRejected(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("settings-empty@example.com", "password-123")
	status, env := k.DoJSON("PATCH", "/api/v1/settings", k.Token, map[string]any{})
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "validation_failed", env.Error.Code)
}

func TestSettingsFlow_BoundariesAccepted(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("settings-bounds@example.com", "password-123")
	status, env := k.DoJSON("PATCH", "/api/v1/settings", k.Token, map[string]any{
		"notify_hourly_cap":     200,
		"grace_seconds":         0,
		"wait_seconds":          10,
		"followup_seconds":      300,
		"instruction_ttl_hours": 720,
		"locale":                "en-US",
	})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	s := settingsOf(t, k)
	assert.Equal(t, float64(0), s["grace_seconds"])
	assert.Equal(t, "en-US", s["locale"])
}

func TestSettingsFlow_APITokenForbidden(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("settings-token@example.com", "password-123")
	apiToken := k.CreateAPIToken("hook 机")
	status, env := k.DoJSON("GET", "/api/v1/settings", apiToken, nil)
	require.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "forbidden", env.Error.Code)
}
