// 票 01 的黑盒用例：首次初始化的状态、提交、拒绝、限流与 SMTP 覆盖。
// 全部经生产装配（真实路由、真实仓储、临时库），用 testkit 宿主；
// 假邮件渠道让注册/验证路径可断言，SMTP 覆盖的优先级在 pkg/mail 单测里覆盖。
package app_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/config"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/repository/codec"
)

const setupTestCode = "AB12CD34"

// setupConfig 返回固定初始化码的测试配置。
func setupConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := testkit.NewTestConfig(t)
	cfg.Setup.Code = setupTestCode
	return cfg
}

// setupStatusData 是 GET /setup/status 的 data 形态。
type setupStatusData struct {
	Initialized             bool   `json:"initialized"`
	RegistrationModeDefault string `json:"registration_mode_default"`
	SMTP                    *struct {
		Configured bool   `json:"configured"`
		Host       string `json:"host"`
		Port       int    `json:"port"`
		Username   string `json:"username"`
		From       string `json:"from"`
		Encryption string `json:"encryption"`
	} `json:"smtp"`
}

// getSetupStatus 发 GET /setup/status 并解析 data。
func getSetupStatus(t *testing.T, k *testkit.Kit) (int, testkit.Envelope, setupStatusData) {
	t.Helper()
	status, env := k.DoJSON(http.MethodGet, "/api/v1/setup/status", "", nil)
	var data setupStatusData
	require.NoError(t, json.Unmarshal(env.Data, &data))
	return status, env, data
}

// validSetupBody 返回一份合法的初始化请求。
func validSetupBody() map[string]any {
	return map[string]any{
		"code":              setupTestCode,
		"email":             "first-admin@example.com",
		"password":          "first-admin-password",
		"registration_mode": "closed",
		"smtp": map[string]any{
			"host":       "smtp.override.test",
			"port":       2525,
			"username":   "override-user",
			"password":   "smtp-override-secret",
			"from":       "Ops <ops@override.test>",
			"encryption": "smtps",
		},
	}
}

// TestSetupStatus_UninitializedAndHidesPassword：未初始化时带出注册方式
// 默认值与配置里的 SMTP，但绝不回传口令。
func TestSetupStatus_UninitializedAndHidesPassword(t *testing.T) {
	k := testkit.New(t, testkit.Options{Cfg: setupConfig(t)})
	status, env, data := getSetupStatus(t, k)
	require.Equal(t, http.StatusOK, status)

	assert.False(t, data.Initialized)
	assert.Equal(t, "open", data.RegistrationModeDefault)
	require.NotNil(t, data.SMTP)
	assert.True(t, data.SMTP.Configured)
	assert.Equal(t, "smtp.test", data.SMTP.Host)
	assert.Equal(t, 587, data.SMTP.Port)
	assert.Equal(t, "starttls", data.SMTP.Encryption)

	raw := string(env.Data)
	assert.NotContains(t, raw, "testkit-smtp-password", "状态接口绝不回传口令")
	assert.NotContains(t, raw, `"password"`, "状态接口不含口令字段")
}

// TestSetup_StartupLogPrintsCode：未初始化时启动日志打印配置的初始化码。
// “初始化后不再打印”由 services/setup 的单测覆盖（Code 返回空串）。
func TestSetup_StartupLogPrintsCode(t *testing.T) {
	cfg := setupConfig(t)
	rec := testkit.NewLogRecorder()
	k := testkit.New(t, testkit.Options{Cfg: cfg, Log: rec.Logger()})
	assert.Contains(t, rec.Output(), "首次初始化")
	assert.Contains(t, rec.Output(), setupTestCode)

	status, env := k.PostJSON("/api/v1/setup", validSetupBody())
	require.Equal(t, http.StatusCreated, status, "%+v", env.Error)

	// 初始化完成后当前进程的码必须作废：状态接口不再带出表单默认值。
	_, _, data := getSetupStatus(t, k)
	assert.True(t, data.Initialized)
}

// TestSetup_Success：创建 admin、写注册方式、加密持久化 SMTP、签发令牌，
// 之后状态变为已初始化且提交接口恒回 409。
func TestSetup_Success(t *testing.T) {
	cfg := setupConfig(t)
	k := testkit.New(t, testkit.Options{Cfg: cfg})

	status, env := k.PostJSON("/api/v1/setup", validSetupBody())
	require.Equal(t, http.StatusCreated, status, "%+v", env.Error)

	var data struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		User         struct {
			ID     string `json:"id"`
			Email  string `json:"email"`
			Role   string `json:"role"`
			Status string `json:"status"`
		} `json:"user"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &data))
	assert.NotEmpty(t, data.AccessToken)
	assert.NotEmpty(t, data.RefreshToken)
	assert.Equal(t, "first-admin@example.com", data.User.Email)
	assert.Equal(t, model.UserRoleAdmin, data.User.Role)
	assert.Equal(t, model.UserStatusActive, data.User.Status)

	// 用户已落库：已验证、active、admin。
	var user model.User
	require.NoError(t, k.DB.Where("email = ?", data.User.Email).First(&user).Error)
	assert.Equal(t, model.UserRoleAdmin, user.Role)
	assert.Equal(t, model.UserStatusActive, user.Status)
	require.NotNil(t, user.EmailVerifiedAt)

	// 注册方式已写入 system_settings。
	var regSetting model.SystemSetting
	require.NoError(t, k.DB.Where("key = ?", model.SystemSettingKeyRegistrationMode).First(&regSetting).Error)
	assert.Equal(t, model.RegistrationModeClosed, model.RegistrationModeOf(regSetting.Value))

	// SMTP 覆盖已持久化，口令是密文且能用密钥表还原。
	var smtpSetting model.SystemSetting
	require.NoError(t, k.DB.Where("key = ?", model.SystemSettingKeySMTP).First(&smtpSetting).Error)
	raw, err := json.Marshal(smtpSetting.Value)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "smtp.override.test")
	assert.NotContains(t, string(raw), "smtp-override-secret", "SMTP 口令必须以密文存储")

	keyring, err := crypto.NewKeyring(cfg.Crypto.MasterKeys, cfg.Crypto.ActiveKey)
	require.NoError(t, err)
	decoded, ok, err := mail.SMTPOverrideFromSetting(smtpSetting.Value, codec.New(keyring))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "smtp-override-secret", decoded.Password)
	assert.Equal(t, "smtps", decoded.Encryption)

	// 已初始化：状态只报 initialized=true，提交接口 409。
	_, _, data2 := getSetupStatus(t, k)
	assert.True(t, data2.Initialized)
	assert.Nil(t, data2.SMTP)
	assert.Empty(t, data2.RegistrationModeDefault)

	status, env = k.PostJSON("/api/v1/setup", validSetupBody())
	require.Equal(t, http.StatusConflict, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeAlreadyInitialized, env.Error.Code)
}

// TestSetup_WrongCode：初始化码错误回 403 invalid_setup_code，且不改库。
func TestSetup_WrongCode(t *testing.T) {
	k := testkit.New(t, testkit.Options{Cfg: setupConfig(t)})
	body := validSetupBody()
	body["code"] = "WRONG999"
	status, env := k.PostJSON("/api/v1/setup", body)
	require.Equal(t, http.StatusForbidden, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeInvalidSetupCode, env.Error.Code)

	var count int64
	require.NoError(t, k.DB.Model(&model.User{}).Count(&count).Error)
	assert.Zero(t, count, "码错误不得创建用户")
}

// TestSetup_RateLimited：同一地址每分钟 10 次尝试，第 11 次回 429；
// 假时钟推进一分钟后恢复。
func TestSetup_RateLimited(t *testing.T) {
	k := testkit.New(t, testkit.Options{Cfg: setupConfig(t)})
	body := validSetupBody()
	body["code"] = "WRONG999"
	for i := 0; i < 10; i++ {
		status, env := k.PostJSON("/api/v1/setup", body)
		require.Equal(t, http.StatusForbidden, status, "第 %d 次应是码错误", i+1)
		require.Equal(t, model.CodeInvalidSetupCode, env.Error.Code)
	}
	status, env := k.PostJSON("/api/v1/setup", body)
	require.Equal(t, http.StatusTooManyRequests, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeRateLimited, env.Error.Code)
	require.NotNil(t, env.Meta)
	assert.Contains(t, env.Meta, "retry_after")

	// 推进一分钟后重新放行：正确的码可以完成初始化。
	k.Clock.Advance(time.Minute)
	status, env = k.PostJSON("/api/v1/setup", validSetupBody())
	require.Equal(t, http.StatusCreated, status, "%+v", env.Error)
}

// TestSetup_Validation：注册方式与 SMTP 取值沿用现有校验，回 400。
func TestSetup_Validation(t *testing.T) {
	cases := []struct {
		name      string
		mutate    func(map[string]any)
		wantField string
	}{
		{
			name:      "registration_mode_invite",
			mutate:    func(b map[string]any) { b["registration_mode"] = "invite" },
			wantField: "registration_mode",
		},
		{
			name:      "smtp_bad_encryption",
			mutate:    func(b map[string]any) { b["smtp"].(map[string]any)["encryption"] = "ssl-maybe" },
			wantField: "smtp.encryption",
		},
		{
			name:      "smtp_bad_port",
			mutate:    func(b map[string]any) { b["smtp"].(map[string]any)["port"] = 70000 },
			wantField: "smtp.port",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k := testkit.New(t, testkit.Options{Cfg: setupConfig(t)})
			body := validSetupBody()
			tc.mutate(body)
			status, env := k.PostJSON("/api/v1/setup", body)
			require.Equal(t, http.StatusBadRequest, status)
			require.NotNil(t, env.Error)
			assert.Equal(t, model.CodeValidationFailed, env.Error.Code)
			require.NotEmpty(t, env.Error.Details)
			assert.Equal(t, tc.wantField, env.Error.Details[0].Field)
		})
	}
}

// TestSetup_CLIAdminAddStillWorks：初始化完成后命令行仍可创建用户。
func TestSetup_CLIAdminAddStillWorks(t *testing.T) {
	k := testkit.New(t, testkit.Options{Cfg: setupConfig(t)})
	status, env := k.PostJSON("/api/v1/setup", validSetupBody())
	require.Equal(t, http.StatusCreated, status, "%+v", env.Error)

	k.AddAdminUser("cli-second@example.com", "cli-second-password", model.UserRoleUser)
	var user model.User
	require.NoError(t, k.DB.Where("email = ?", "cli-second@example.com").First(&user).Error)
	assert.Equal(t, model.UserRoleUser, user.Role)
	assert.Equal(t, model.UserStatusActive, user.Status)
}

// TestSetup_StatusInitializedAfterCLI：已有管理员时（命令行创建）状态即
// 已初始化，提交接口拒绝。
func TestSetup_StatusInitializedAfterCLI(t *testing.T) {
	k := testkit.New(t, testkit.Options{Cfg: setupConfig(t)})
	k.AddAdminUser("bootstrap@example.com", "bootstrap-password", model.UserRoleAdmin)

	_, _, data := getSetupStatus(t, k)
	assert.True(t, data.Initialized)

	status, env := k.PostJSON("/api/v1/setup", validSetupBody())
	require.Equal(t, http.StatusConflict, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeAlreadyInitialized, env.Error.Code)
}
