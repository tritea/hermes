package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/services"
	servicesauth "git.podcode.net/podcode/hermes/services/auth"
)

// loginIn 执行登录并返回结果（成功时含令牌）。
// 客户地址与浏览器标识写进 context，模拟传输层入口的行为。
func loginIn(t *testing.T, h *harness, email, password, ip string) (model.IssuedLogin, error) {
	t.Helper()
	ctx := contextx.WithUserAgent(contextx.WithIP(context.Background(), ip), "UA/1")
	return h.Svc.Login(ctx, servicesauth.LoginInput{Email: email, Password: password})
}

func TestLogin_Success(t *testing.T) {
	h := start(t)
	id := h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)

	issued, err := loginIn(t, h, "u@example.com", "pw-12345678", "1.2.3.4")
	require.NoError(t, err)
	require.NotEmpty(t, issued.AccessToken)
	require.NotEmpty(t, issued.RefreshToken)

	// 令牌内容：uid 与 sid 对得上，有效期 2 小时。
	var claims jwt.MapClaims
	_, err = jwt.ParseWithClaims(issued.AccessToken, &claims, func(*jwt.Token) (any, error) {
		return []byte(testSecret), nil
	}, jwt.WithTimeFunc(h.Clock.Now))
	require.NoError(t, err)
	assert.Equal(t, id, claims["uid"])
	sid, _ := claims["sid"].(string)
	require.NotEmpty(t, sid)
	assert.InDelta(t, 7200, issued.ExpiresIn, 1)

	// 登录记录落库：refresh 散列与浏览器标识。
	var session model.LoginSession
	require.NoError(t, h.DB.Where("id = ?", sid).First(&session).Error)
	assert.Equal(t, id, session.UserID)
	assert.Equal(t, "1.2.3.4", session.IP)
	assert.Equal(t, "UA/1", session.UserAgent)
	require.Len(t, session.RefreshHash, 64)
	assert.True(t, session.ExpiresAt.After(h.Clock.Now()), "refresh 有效期在将来")

	// 用户视图与设置。
	assert.Equal(t, id, issued.User.ID)
	assert.Equal(t, "zh-CN", issued.Settings.Locale)
	assert.Positive(t, issued.ExpiresIn)

	// 审计：auth.login。
	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditAuthLogin).First(&audit).Error)
	assert.Equal(t, id, audit.UserID)
}

func TestLogin_WrongPassword(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)

	_, err := loginIn(t, h, "u@example.com", "wrong-password", "1.2.3.4")
	require.Error(t, err)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)
	assert.Equal(t, model.CodeInvalidCredentials, e.Code)

	// 审计：auth.login_failed 带用户与原因。
	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditAuthLoginFailed).First(&audit).Error)
	assert.Equal(t, model.AuditTargetUser, audit.TargetType)
	assert.Equal(t, "bad_password", audit.Meta["reason"])
}

func TestLogin_UnknownEmail(t *testing.T) {
	h := start(t)
	_, err := loginIn(t, h, "ghost@example.com", "pw-12345678", "1.2.3.4")
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)
	assert.Equal(t, model.CodeInvalidCredentials, e.Code, "未知邮箱与错码同码")

	// 审计不带用户 ID（没有操作者），原因 unknown_email。
	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditAuthLoginFailed).First(&audit).Error)
	assert.Empty(t, audit.UserID)
	assert.Equal(t, "unknown_email", audit.Meta["reason"])
}

func TestLogin_PendingAndDisabled(t *testing.T) {
	h := start(t)
	h.seedUser(t, "p@example.com", "pw-12345678", "user", model.UserStatusPending)
	h.seedUser(t, "d@example.com", "pw-12345678", "user", model.UserStatusDisabled)

	// 待验证：正确口令也进不了，返回 email_not_verified。
	_, err := loginIn(t, h, "p@example.com", "pw-12345678", "1.2.3.4")
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)
	assert.Equal(t, model.CodeEmailNotVerified, e.Code)

	// 待验证用户错码：invalid_credentials（口令校验在前）。
	_, err = loginIn(t, h, "p@example.com", "wrong-password", "1.2.3.4")
	require.ErrorAs(t, err, &e)
	assert.Equal(t, model.CodeInvalidCredentials, e.Code)

	// 停用：account_disabled。
	_, err = loginIn(t, h, "d@example.com", "pw-12345678", "1.2.3.4")
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)
	assert.Equal(t, model.CodeAccountDisabled, e.Code)
}

func TestLogin_BackoffWithFakeClock(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)

	// 15 分钟内 5 次失败后开始延迟。
	for i := 0; i < 5; i++ {
		_, err := loginIn(t, h, "u@example.com", "wrong-password", "9.9.9.9")
		require.Equal(t, 401, statusOf(t, err), "第 %d 次失败应 401", i+1)
	}
	var e *services.Error
	// 第 6 次：即使用正确口令也 429，起步延迟 1 分钟；被拦的尝试本身也是失败，
	// 所以下一轮延迟翻倍。
	_, err := loginIn(t, h, "u@example.com", "pw-12345678", "9.9.9.9")
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 429, e.Status)
	assert.Equal(t, model.CodeRateLimited, e.Code)
	assert.EqualValues(t, 60, e.RetryAfterSeconds())

	h.Clock.Advance(time.Minute + time.Second)
	_, err = loginIn(t, h, "u@example.com", "pw-12345678", "9.9.9.9")
	require.ErrorAs(t, err, &e)
	assert.EqualValues(t, 120, e.RetryAfterSeconds(), "延迟翻倍")

	// 滑动窗口整段滑走（15 分钟）后回到干净状态：正确口令登录成功。
	h.Clock.Advance(20 * time.Minute)
	_, err = loginIn(t, h, "u@example.com", "pw-12345678", "9.9.9.9")
	require.NoError(t, err, "窗口滑走后不做永久锁定")

	// 成功之后再来一轮失败：从头计数（退避已重置）。
	for i := 0; i < 5; i++ {
		_, err := loginIn(t, h, "u@example.com", "wrong-password", "9.9.9.9")
		require.Equal(t, 401, statusOf(t, err))
	}
	_, err = loginIn(t, h, "u@example.com", "pw-12345678", "9.9.9.9")
	require.ErrorAs(t, err, &e)
	assert.EqualValues(t, 60, e.RetryAfterSeconds(), "成功重置后退避从 1 分钟重新起步")
}

func TestLogin_BackoffKeysByUserAndIP(t *testing.T) {
	h := start(t)
	h.seedUser(t, "a@example.com", "pw-12345678", "user", model.UserStatusActive)
	h.seedUser(t, "b@example.com", "pw-12345678", "user", model.UserStatusActive)

	// 用户 A 失败 5 次（地址 9.9.9.9）：A 的用户键进入退避。
	for i := 0; i < 5; i++ {
		_, err := loginIn(t, h, "a@example.com", "wrong-password", "9.9.9.9")
		require.Equal(t, 401, statusOf(t, err))
	}
	// 别的用户从别的地址不受影响。
	_, err := loginIn(t, h, "b@example.com", "pw-12345678", "8.8.8.8")
	require.NoError(t, err, "别的用户不受影响")

	// B 从新地址失败 5 次：B 的用户键也进入退避，跨地址拦截。
	for i := 0; i < 5; i++ {
		_, err := loginIn(t, h, "b@example.com", "wrong-password", "7.7.7.7")
		require.Equal(t, 401, statusOf(t, err))
	}
	_, err = loginIn(t, h, "b@example.com", "pw-12345678", "8.8.8.8")
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 429, e.Status, "按用户计数跨地址生效")

	// 滑动窗口整段滑走后全部清零。
	h.Clock.Advance(20 * time.Minute)

	// 地址键独立合计：A、B 轮流从同一地址失败，每用户只有 2 次（<5）。
	for i := 0; i < 2; i++ {
		_, err := loginIn(t, h, "a@example.com", "wrong-password", "9.9.9.9")
		require.Equal(t, 401, statusOf(t, err))
		_, err = loginIn(t, h, "b@example.com", "wrong-password", "9.9.9.9")
		require.Equal(t, 401, statusOf(t, err))
	}
	// 地址合计 4 次；再来一次错码（第 5 次地址失败，仍是 401）。
	_, err = loginIn(t, h, "a@example.com", "wrong-password", "9.9.9.9")
	require.Equal(t, 401, statusOf(t, err))

	// 之后同地址的正确口令尝试：地址键已满 5 次失败，429。
	_, err = loginIn(t, h, "a@example.com", "pw-12345678", "9.9.9.9")
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 429, e.Status, "地址合计 5 次失败，地址键生效")

	// 换地址：用户键只有 3 次（<5），放行。
	_, err = loginIn(t, h, "a@example.com", "pw-12345678", "5.5.5.5")
	require.NoError(t, err, "换地址后只受用户键约束")
}

func TestIssueLogin_WritesSessionAndSettings(t *testing.T) {
	h := start(t)
	id := h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)

	issued, err := h.Svc.IssueLogin(
		contextx.WithUserAgent(contextx.WithIP(context.Background(), "3.3.3.3"), "UA/2"),
		userByID(t, h, id))
	require.NoError(t, err)
	assert.NotEmpty(t, issued.RefreshToken)
	assert.NotEmpty(t, issued.AccessToken)
	assert.Equal(t, id, issued.User.ID)
	assert.Equal(t, "zh-CN", issued.Settings.Locale)
}

// userByID 从库里取用户（供 IssueLogin 直测）。
func userByID(t *testing.T, h *harness, id string) *model.User {
	t.Helper()
	var user model.User
	require.NoError(t, h.DB.Where("id = ?", id).First(&user).Error)
	return &user
}
