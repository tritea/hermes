// testkit 自身的冒烟用例：黑盒缝必须能起来，否则所有用例一起失效。
package testkit

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNew_BootsKitWithTempSQLite(t *testing.T) {
	k := New(t)
	require.NotEmpty(t, k.Base)
	require.NotNil(t, k.Client)
	require.NotNil(t, k.Clock)
	assert.Equal(t, "2026-01-01", k.Clock.Now().Format("2006-01-02"))
}

func TestNewTestConfig_FillsTestValues(t *testing.T) {
	cfg := NewTestConfig(t)
	assert.Equal(t, "sqlite", cfg.Database.Driver)
	assert.Equal(t, "k1", cfg.Crypto.ActiveKey)
	assert.NotEmpty(t, cfg.Auth.JWTSecret)
	assert.GreaterOrEqual(t, len(cfg.Auth.JWTSecret), 32, "JWT 密钥要有真实长度")
	for id, key := range cfg.Crypto.MasterKeys {
		assert.NotEmpty(t, key, "主密钥 %s 不应为空", id)
	}
}

// testkit 的固定配置必须通过启动校验：黑盒用例测的是合法配置下的行为。
func TestNewTestConfig_PassesValidationAndBoots(t *testing.T) {
	cfg := NewTestConfig(t)
	require.NoError(t, cfg.Validate(), "固定测试配置必须是合法配置")

	k := New(t, Options{Cfg: cfg})
	resp, err := k.Client.Get(k.Base + "/healthz")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestPgTestURLs_DeriveAdminAndTestURLs(t *testing.T) {
	adminURL, testURL, name, err := pgTestURLs("postgres://h:h@127.0.0.1:5432/hermes_test?sslmode=disable")
	require.NoError(t, err)
	assert.Equal(t, "postgres://h:h@127.0.0.1:5432/postgres?sslmode=disable", adminURL)
	assert.Contains(t, testURL, "/hermes_it_")
	assert.Contains(t, name, "hermes_it_")
}

func TestPgTestURLs_RejectsGarbage(t *testing.T) {
	_, _, _, err := pgTestURLs("://nope")
	require.Error(t, err)
}

func TestNew_WithOptionsOverride(t *testing.T) {
	cfg := NewTestConfig(t)
	cfg.Log.Level = "error"
	k := New(t, Options{Cfg: cfg})
	require.NotEmpty(t, k.Base)
}

// TestKit_FullAuthFlowSmoke 用 kit 帮助函数走通注册→收码→验证→登录：
// 黑盒缝自身也要被覆盖，否则所有依赖它的用例一起失效。
func TestKit_FullAuthFlowSmoke(t *testing.T) {
	k := New(t)
	require.Empty(t, k.Mail.Sent(), "新 kit 的假渠道是空的")

	// 注册关闭：没有引导用户。
	status, env := k.Register("first@example.com", "pw-12345678")
	require.Equal(t, http.StatusForbidden, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "registration_closed", env.Error.Code)

	// 命令行同一业务路径创建引导用户。
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")

	status, env = k.Register("u@example.com", "pw-12345678")
	require.Equal(t, http.StatusAccepted, status)
	require.True(t, env.Success)
	require.Nil(t, env.Error)
	require.Len(t, k.Mail.Sent(), 1, "注册应发一封验证码邮件")

	code := k.Mail.LastCode()
	require.Len(t, code, 6, "LastCode 从假渠道截获验证码")

	status, env = k.VerifyEmail("u@example.com", code)
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, k.Token, "VerifyEmail 填充 Access Token")

	status, env = k.Login("u@example.com", "pw-12345678")
	require.Equal(t, http.StatusOK, status)
	var data struct {
		ExpiresIn int64 `json:"expires_in"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &data))
	assert.EqualValues(t, 7200, data.ExpiresIn)

	// 错口令仍是 401。
	status, env = k.Login("u@example.com", "wrong-password")
	require.Equal(t, http.StatusUnauthorized, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "invalid_credentials", env.Error.Code)
}

// TestKit_DoJSONAndTokenPair 新的缝助手自身也要冒烟：多设备用例靠它们
// 带各自的令牌与浏览器标识。
func TestKit_DoJSONAndTokenPair(t *testing.T) {
	k := New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")

	status, env := k.LoginWithUA("root@example.com", "pw-12345678", "UA/kit")
	require.Equal(t, http.StatusOK, status)
	access, refresh := TokenPair(t, env)
	require.NotEmpty(t, access)
	require.NotEmpty(t, refresh)

	// DoJSON 带 token：me 通。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/auth/me", access, nil)
	require.Equal(t, http.StatusOK, status)
	require.True(t, env.Success)

	// DoJSON 不带 token：401。
	status, _ = k.DoJSON(http.MethodGet, "/api/v1/auth/me", "", nil)
	require.Equal(t, http.StatusUnauthorized, status)

	// 续期 + 退出：204 无正文返回空包络。
	status, env = k.DoJSON(http.MethodPost, "/api/v1/auth/refresh", "", map[string]string{"refresh_token": refresh})
	require.Equal(t, http.StatusOK, status)
	_, refresh2 := TokenPair(t, env)
	status, env = k.DoJSON(http.MethodPost, "/api/v1/auth/logout", "", map[string]string{"refresh_token": refresh2})
	require.Equal(t, http.StatusNoContent, status)
	require.Equal(t, Envelope{}, env, "204 无正文时空包络")

	// PostJSONAs 显式头；假渠道 Reset 清空记录。
	status, _ = k.PostJSONAs("/api/v1/auth/login",
		map[string]string{"email": "root@example.com", "password": "pw-12345678"},
		map[string]string{"User-Agent": "UA/kit-2"})
	require.Equal(t, http.StatusOK, status)
	k.Mail.Reset()
	assert.Empty(t, k.Mail.Sent())
}
