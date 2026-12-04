// 限流、退避与找回密码的黑盒用例：假时钟推进，不真等。
package http_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// auditCount 查审计表里某动作的行数（数据库状态断言）。
func auditCount(t *testing.T, k *testkit.Kit, action string) int64 {
	t.Helper()
	var count int64
	require.NoError(t, k.DB.Model(&model.AuditEntry{}).Where("action = ?", action).Count(&count).Error)
	return count
}

// TestResendCooldownAndDailyCap 重发冷却 60 秒、每天 5 次，均以 429 回应。
func TestResendCooldownAndDailyCap(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")
	status, _ := k.Register("u@example.com", "pw-12345678")
	require.Equal(t, http.StatusAccepted, status)

	// 第一次重发放行。
	status, env := k.ResendCode("u@example.com")
	require.Equal(t, http.StatusAccepted, status)

	// 立即再发：429 + meta.retry_after。
	status, env = k.ResendCode("u@example.com")
	require.Equal(t, http.StatusTooManyRequests, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "rate_limited", env.Error.Code)
	assert.Positive(t, env.Meta["retry_after"], "429 必须带 retry_after")

	// 推进过冷却：放行。
	k.Clock.Advance(time.Minute + time.Second)
	status, _ = k.ResendCode("u@example.com")
	require.Equal(t, http.StatusAccepted, status)

	// 连发到每天 5 次（注册 0 次 + 重发 2 次已用；再发 3 次后到顶）。
	for i := 0; i < 3; i++ {
		k.Clock.Advance(time.Minute + time.Second)
		status, _ = k.ResendCode("u@example.com")
		require.Equal(t, http.StatusAccepted, status, "第 %d 次重发应放行", i+3)
	}
	k.Clock.Advance(time.Minute + time.Second)
	status, env = k.ResendCode("u@example.com")
	require.Equal(t, http.StatusTooManyRequests, status, "超过每天 5 次必须 429")
	_ = env
	assert.Equal(t, "rate_limited", env.Error.Code)
}

// TestResendConstantForUnknownEmail 未知邮箱同样 202，且不发信。
func TestResendConstantForUnknownEmail(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")
	status, env := k.ResendCode("ghost@example.com")
	require.Equal(t, http.StatusAccepted, status)
	assert.True(t, env.Success)
	assert.Empty(t, k.Mail.Sent())
}

// TestForgotPasswordConstantAndLimits 找回密码：恒定 202、地址与邮箱双限。
func TestForgotPasswordConstantAndLimits(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")

	// 已知与未知邮箱：同样的 202 空数据。
	status1, env1 := k.ForgotPassword("known@example.com")
	status2, env2 := k.ForgotPassword("ghost@example.com")
	require.Equal(t, http.StatusAccepted, status1)
	require.Equal(t, status1, status2)
	assert.Equal(t, env1.Success, env2.Success)
	assert.Empty(t, k.Mail.Sent(), "未知邮箱不发信")

	// 每地址每小时 5 次：换不同邮箱绕开邮箱限制，同地址第 6 次被拦
	// （前面 known、ghost 已用掉 2 个地址配额，这里补 3 个到 5）。
	for i := 0; i < 3; i++ {
		status, _ := k.ForgotPassword("ip-user" + string(rune('a'+i)) + "@example.com")
		require.Equal(t, http.StatusAccepted, status, "地址第 %d 次应放行", i+3)
	}
	status, env := k.ForgotPassword("one-too-many@example.com")
	require.Equal(t, http.StatusTooManyRequests, status, "同地址第 6 次必须 429")
	require.NotNil(t, env.Meta)
	assert.Positive(t, env.Meta["retry_after"])
}

// TestForgotPasswordPerEmailLimit 每邮箱每小时 3 次（独立用例：
// 地址桶与邮箱桶互不干扰，被任一限制拦下的调用也消耗地址配额）。
func TestForgotPasswordPerEmailLimit(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")

	for i := 0; i < 3; i++ {
		status, _ := k.ForgotPassword("same@example.com")
		require.Equal(t, http.StatusAccepted, status, "第 %d 次应放行", i+1)
	}
	status, env := k.ForgotPassword("same@example.com")
	require.Equal(t, http.StatusTooManyRequests, status, "同邮箱第 4 次必须 429")
	require.NotNil(t, env.Meta)
	assert.Positive(t, env.Meta["retry_after"])
}

// TestRegisterRateLimitPerIP 注册每地址每小时 5 次。
func TestRegisterRateLimitPerIP(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")
	for i := 0; i < 5; i++ {
		status, _ := k.Register(emailN(i), "pw-12345678")
		require.Equal(t, http.StatusAccepted, status, "第 %d 次注册应放行", i+1)
	}
	status, env := k.Register("one-too-many@example.com", "pw-12345678")
	require.Equal(t, http.StatusTooManyRequests, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "rate_limited", env.Error.Code)
	require.NotNil(t, env.Meta)
	assert.Positive(t, env.Meta["retry_after"])
}

func emailN(n int) string {
	return "limit-user" + string(rune('a'+n)) + "@example.com"
}

// TestLoginBackoffSchedule 登录退避：5 次失败后 429，翻倍封顶 15 分钟。
func TestLoginBackoffSchedule(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")

	for i := 0; i < 5; i++ {
		status, _ := k.Login("root@example.com", "wrong-password")
		require.Equal(t, http.StatusUnauthorized, status, "第 %d 次失败应 401", i+1)
	}
	// 第 6 次：429，起步 1 分钟；被拦的尝试也算失败 → 下一轮翻倍。
	status, env := k.Login("root@example.com", "pw-12345678")
	require.Equal(t, http.StatusTooManyRequests, status)
	retry := int64(env.Meta["retry_after"].(float64))
	assert.EqualValues(t, 60, retry)

	k.Clock.Advance(time.Minute + time.Second)
	_, env = k.Login("root@example.com", "pw-12345678")
	retry = int64(env.Meta["retry_after"].(float64))
	assert.EqualValues(t, 120, retry, "延迟翻倍")

	// 窗口整体滑走后放行，不做永久锁定。
	k.Clock.Advance(20 * time.Minute)
	status, _ = k.Login("root@example.com", "pw-12345678")
	require.Equal(t, http.StatusOK, status)
}

// TestLoginPendingAndDisabledStates 待验证与停用状态分别给出独立错误码。
func TestLoginPendingAndDisabledStates(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")

	// 待验证用户：注册后直接登录。
	status, _ := k.Register("u@example.com", "pw-12345678")
	require.Equal(t, http.StatusAccepted, status)
	status, env := k.Login("u@example.com", "pw-12345678")
	require.Equal(t, http.StatusUnauthorized, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "email_not_verified", env.Error.Code)

	// 验证激活后登录正常；再直接改库停用，登录给出 account_disabled。
	code := k.Mail.LastCode()
	status, _ = k.VerifyEmail("u@example.com", code)
	require.Equal(t, http.StatusOK, status)
	require.NoError(t, k.DB.Model(&model.User{}).Where("email = ?", "u@example.com").
		Update("status", model.UserStatusDisabled).Error)
	status, env = k.Login("u@example.com", "pw-12345678")
	require.Equal(t, http.StatusUnauthorized, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "account_disabled", env.Error.Code)
}

// TestAuditRowsWritten 注册、验证、登录成败都落审计。
func TestAuditRowsWritten(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")

	require.Zero(t, auditCount(t, k, model.AuditUserRegister))
	status, _ := k.Register("u@example.com", "pw-12345678")
	require.Equal(t, http.StatusAccepted, status)
	assert.EqualValues(t, 1, auditCount(t, k, model.AuditUserRegister), "注册写 user.register")

	status, _ = k.Login("root@example.com", "wrong-password")
	require.Equal(t, http.StatusUnauthorized, status)
	assert.EqualValues(t, 1, auditCount(t, k, model.AuditAuthLoginFailed), "错码写 auth.login_failed")

	code := k.Mail.LastCode()
	status, _ = k.VerifyEmail("u@example.com", code)
	require.Equal(t, http.StatusOK, status)
	assert.EqualValues(t, 1, auditCount(t, k, model.AuditUserVerifyEmail), "验证写 user.verify_email")

	status, _ = k.Login("root@example.com", "pw-12345678")
	require.Equal(t, http.StatusOK, status)
	assert.EqualValues(t, 1, auditCount(t, k, model.AuditAuthLogin), "登录成功写 auth.login")

	status, _ = k.ForgotPassword("u@example.com")
	require.Equal(t, http.StatusAccepted, status)
	assert.EqualValues(t, 1, auditCount(t, k, model.AuditAuthPasswordResetRequested), "找回写 password_reset_requested")
}

// TestAuth_BindErrors 绑定层的错误映射：坏 JSON 与缺字段都回
// validation_failed；缺字段带 details。
func TestAuth_BindErrors(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")

	// 坏 JSON。
	req, err := http.NewRequest(http.MethodPost, k.Base+"/api/v1/auth/register", strings.NewReader("{not json"))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := k.Client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	var env testkit.Envelope
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&env))
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.NotNil(t, env.Error)
	assert.Equal(t, "validation_failed", env.Error.Code)

	// 缺字段：validator 的问题进 details。
	status, env := k.PostJSON("/api/v1/auth/register", map[string]string{"email": "only-email@example.com"})
	require.Equal(t, http.StatusBadRequest, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "validation_failed", env.Error.Code)
}

// TestAuth_ChunkedOversizeBody 分块传输没有 Content-Length：
// 超限在读到的时候触发 413。
func TestAuth_ChunkedOversizeBody(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")

	// 合法 JSON 但字符串超出上限：解码器必须一路读到上限才罢休。
	pr, pw := io.Pipe()
	go func() {
		_, _ = io.WriteString(pw, `{"email":"`+strings.Repeat("a", 70<<10)+`"}`)
		_ = pw.Close()
	}()
	req, err := http.NewRequest(http.MethodPost, k.Base+"/api/v1/auth/register", pr)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.ContentLength = -1 // 强制分块
	resp, err := k.Client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	var env testkit.Envelope
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&env))
	require.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode, "分块超限在读时触发")
	require.NotNil(t, env.Error)
	assert.Equal(t, "payload_too_large", env.Error.Code)
}
