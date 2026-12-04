// 认证接口的黑盒用例：经 testkit 从真实装配一路打到响应包络。
package http_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
)

// runAuthFlowSuite 是认证主流程的共用用例体（SQLite 与 PostgreSQL 各跑一遍）。
func runAuthFlowSuite(t *testing.T) {
	k := testkit.New(t)

	// 第一个用户出现之前注册关闭。
	status, env := k.Register("first@example.com", "pw-12345678")
	require.Equal(t, http.StatusForbidden, status, "空库注册必须 403")
	require.NotNil(t, env.Error)
	assert.Equal(t, "registration_closed", env.Error.Code)

	// 命令行同一条业务路径创建引导用户后，注册开放。
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")

	status, env = k.Register("new@example.com", "pw-12345678")
	require.Equal(t, http.StatusAccepted, status, "注册恒定 202")
	assert.True(t, env.Success)
	require.Nil(t, env.Error, "成功回应的 error 为 null")

	// 假渠道截获验证码，验证后直接登录。
	code := k.Mail.LastCode()
	require.Len(t, code, 6, "验证码 6 位")

	status, env = k.VerifyEmail("new@example.com", code)
	require.Equal(t, http.StatusOK, status, "验证后直接登录")
	var issued struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		User         struct {
			ID            string         `json:"id"`
			Email         string         `json:"email"`
			Role          string         `json:"role"`
			Status        string         `json:"status"`
			EmailVerified bool           `json:"email_verified"`
			CreatedAt     string         `json:"created_at"`
			Settings      map[string]any `json:"settings"`
		} `json:"user"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &issued))
	assert.NotEmpty(t, issued.AccessToken)
	assert.NotEmpty(t, issued.RefreshToken)
	assert.Empty(t, issued.ExpiresIn, "verify-email 的回应不带 expires_in（api.md 第 5 节）")
	assert.Equal(t, "new@example.com", issued.User.Email)
	assert.Equal(t, "user", issued.User.Role)
	assert.Equal(t, "active", issued.User.Status)
	assert.True(t, issued.User.EmailVerified)
	assert.NotEmpty(t, issued.User.CreatedAt)
	assert.EqualValues(t, 15, issued.User.Settings["grace_seconds"], "用户视图带默认设置")

	// 用验证后拿到的 Access Token 登录同样成功（口令在注册时已设定）。
	status, env = k.Login("new@example.com", "pw-12345678")
	require.Equal(t, http.StatusOK, status)
	require.NoError(t, json.Unmarshal(env.Data, &issued))
	assert.NotEmpty(t, issued.AccessToken)
	assert.NotEmpty(t, issued.RefreshToken)
	assert.EqualValues(t, 7200, issued.ExpiresIn, "login 带 expires_in")
	assert.Equal(t, "new@example.com", issued.User.Email)
}

func TestAuthFlow_OnSQLite(t *testing.T) {
	runAuthFlowSuite(t)
}

func TestAuthFlow_OnPostgres(t *testing.T) {
	if os.Getenv("HERMES_TEST_PG_DSN") == "" {
		t.Skip("HERMES_TEST_PG_DSN 未设置：跳过 PostgreSQL 黑盒用例")
	}
	runAuthFlowSuite(t)
}

// TestRegister_ConstantResponse 注册对已存在与新邮箱的回应逐字节一致。
func TestRegister_ConstantResponse(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")

	status1, env1 := k.Register("brand-new@example.com", "pw-12345678")
	status2, env2 := k.Register("brand-new@example.com", "pw-12345678") // 已存在
	require.Equal(t, status1, status2)
	assert.Equal(t, http.StatusAccepted, status1)
	assert.Equal(t, env1, env2, "重复注册的包络与新注册完全一致")
}

// TestLogin_WrongPasswordThenCorrect 错码 401、正确码拿到令牌。
func TestLogin_WrongPasswordThenCorrect(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")

	status, env := k.Login("root@example.com", "wrong-password")
	require.Equal(t, http.StatusUnauthorized, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "invalid_credentials", env.Error.Code)

	status, env = k.Login("root@example.com", "pw-12345678")
	require.Equal(t, http.StatusOK, status)
	assert.True(t, env.Success)
	var data map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &data))
	assert.NotEmpty(t, data["access_token"])
	assert.NotEmpty(t, data["refresh_token"])
	assert.NotEmpty(t, data["expires_in"])
}

// TestLogin_UnknownEmailAndWrongPasswordSameResponse 未知邮箱与错码同回应。
func TestLogin_UnknownEmailAndWrongPasswordSameResponse(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")

	status1, env1 := k.Login("ghost@example.com", "pw-12345678")
	status2, env2 := k.Login("root@example.com", "totally-wrong")
	require.Equal(t, status1, status2)
	require.Equal(t, http.StatusUnauthorized, status1)
	assert.Equal(t, env1.Error, env2.Error, "错误对象一致，不泄露邮箱是否存在")
}

// TestRegister_PasswordRules 口令 8 到 128 个字符、不能与邮箱相同。
func TestRegister_PasswordRules(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")

	cases := []struct {
		name      string
		email     string
		password  string
		wantField string
		wantRule  string
	}{
		{"too short", "u1@example.com", "short", "password", "min"},
		{"same as email", "u2@example.com", "u2@example.com", "password", "ne_email"},
		{"bad email", "not-an-email", "pw-12345678", "email", "email"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, env := k.Register(tc.email, tc.password)
			require.Equal(t, http.StatusBadRequest, status)
			require.NotNil(t, env.Error)
			assert.Equal(t, "validation_failed", env.Error.Code)
		})
	}
}

// TestVerifyEmail_WrongCodeThenSuccess 错码给明确提示且不烧码，正码放行。
func TestVerifyEmail_WrongCodeThenSuccess(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")
	status, _ := k.Register("u@example.com", "pw-12345678")
	require.Equal(t, http.StatusAccepted, status)
	code := k.Mail.LastCode()

	status, env := k.VerifyEmail("u@example.com", "000000")
	require.Equal(t, http.StatusBadRequest, status)
	require.NotNil(t, env.Error)
	assert.Contains(t, env.Error.Message, "验证码不正确")

	status, env = k.VerifyEmail("u@example.com", code)
	require.Equal(t, http.StatusOK, status, "错一次不烧码，正码仍可用")
}

// TestAuth_BodyLimit64KiB 超过 64 KiB 的请求体在进入处理器前就被拒绝。
func TestAuth_BodyLimit64KiB(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")

	huge := bytes.Repeat([]byte("a"), 65<<10)
	req, err := http.NewRequest(http.MethodPost, k.Base+"/api/v1/auth/register", bytes.NewReader(huge))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := k.Client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)
	var env testkit.Envelope
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&env))
	require.NotNil(t, env.Error)
	assert.Equal(t, "payload_too_large", env.Error.Code)
}
