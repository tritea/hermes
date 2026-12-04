package account_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/mail"
	servicesaccount "git.podcode.net/podcode/hermes/services/account"
)

// activeUser 直接建一个已验证 active 用户（不经注册），返回邮箱。
func activeUser(t *testing.T, h *harness, email string) string {
	t.Helper()
	bootstrap(t, h, "root@example.com")
	_, err := h.Svc.CreateVerifiedUser(context.Background(), email, "pw-12345678", "user")
	require.NoError(t, err)
	return email
}

func TestForgotPassword_SendsResetLink(t *testing.T) {
	h := start(t)
	ctx := ctxIP("7.7.7.7")
	email := activeUser(t, h, "u@example.com")

	require.NoError(t, h.Svc.ForgotPassword(ctx, servicesaccount.ForgotInput{Email: email}))

	// 令牌行落库：只有散列，没有明文。
	var reset model.PasswordReset
	require.NoError(t, h.DB.Where("user_id = ?", userIDOf(t, h, email)).First(&reset).Error)
	assert.Len(t, reset.TokenHash, 64, "库中只存 SHA-256 十六进制")
	assert.Equal(t, "7.7.7.7", reset.CreatedIP)

	// 邮件带重置链接：令牌放在 URL 片段（api.md 第 5 节）。
	sent, ok := h.Mail.Last()
	require.True(t, ok)
	assert.Equal(t, mail.SubjectPasswordReset, sent.Subject)
	assert.Contains(t, sent.Body, "https://hermes.test/reset-password#token=")
	token := sent.Body[strings.Index(sent.Body, "#token=")+len("#token="):]
	if i := strings.IndexAny(token, " \t\r\n"); i >= 0 {
		token = token[:i]
	}
	require.Len(t, token, 43, "32 字节 base64url 令牌")
	assert.Equal(t, 64, len(reset.TokenHash), "库里的散列是 64 位十六进制")

	// 审计：password_reset_requested。
	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditAuthPasswordResetRequested).First(&audit).Error)
	assert.Equal(t, userIDOf(t, h, email), audit.TargetID)
}

func TestForgotPassword_UnknownEmailIsConstant(t *testing.T) {
	h := start(t)
	bootstrap(t, h, "root@example.com")
	require.NoError(t, h.Svc.ForgotPassword(ctxIP("7.7.7.7"),
		servicesaccount.ForgotInput{Email: "ghost@example.com"}))
	assert.Empty(t, h.Mail.Sent(), "未知邮箱不发信")

	// 限流配额对未知邮箱同样生效：换地址也绕不开每邮箱每小时 3 次
	// （上面第一次调用已经占掉 1 个，剩 2 个）。
	for i := 0; i < 2; i++ {
		require.NoError(t, h.Svc.ForgotPassword(ctxIP(emailIP(i)),
			servicesaccount.ForgotInput{Email: "ghost@example.com"}),
			"第 %d 次应放行", i+2)
	}
	err := h.Svc.ForgotPassword(ctxIP("7.7.7.8"),
		servicesaccount.ForgotInput{Email: "ghost@example.com"})
	requireRateLimited(t, err, "未知邮箱也受每邮箱每小时 3 次限制")
}

func TestForgotPassword_LimitsPerIPAndEmail(t *testing.T) {
	h := start(t)
	activeUser(t, h, "a@example.com")
	activeUser(t, h, "b@example.com")

	// 每地址每小时 5 次：前 5 次放行。
	for i := 0; i < 5; i++ {
		require.NoError(t, h.Svc.ForgotPassword(ctxIP("9.9.9.9"), servicesaccount.ForgotInput{
			Email: emailAt(i)}))
	}
	err := h.Svc.ForgotPassword(ctxIP("9.9.9.9"), servicesaccount.ForgotInput{Email: "b@example.com"})
	requireRateLimited(t, err, "同地址第 6 次必须 429")

	// 换地址但同一邮箱：每邮箱每小时 3 次。被地址拦下的调用不占邮箱额度，
	// 所以从新地址起还有完整的 3 次。
	for i := 0; i < 3; i++ {
		require.NoError(t, h.Svc.ForgotPassword(ctxIP(emailIP(i)), servicesaccount.ForgotInput{
			Email: "b@example.com"}), "第 %d 次应放行", i+1)
	}
	err = h.Svc.ForgotPassword(ctxIP("11.11.11.11"), servicesaccount.ForgotInput{Email: "b@example.com"})
	requireRateLimited(t, err, "同邮箱第 4 次必须 429")
}

func TestForgotPassword_NonActiveUsersGetNothing(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	bootstrap(t, h, "root@example.com")

	// 待验证用户不发重置信（它走验证码路径）。
	registerT(t, h, "pending@example.com", "pw-12345678", "1.2.3.4")
	require.NoError(t, h.Svc.ForgotPassword(ctxIP("7.7.7.7"), servicesaccount.ForgotInput{Email: "pending@example.com"}))

	// 停用用户也不发。
	_, err := h.Svc.CreateVerifiedUser(ctx, "gone@example.com", "pw-12345678", "user")
	require.NoError(t, err)
	disableUser(t, h, "gone@example.com")
	require.NoError(t, h.Svc.ForgotPassword(ctxIP("7.7.7.7"), servicesaccount.ForgotInput{Email: "gone@example.com"}))

	// 注册发的验证码邮件之外，不应再有重置信。
	sent := h.Mail.Sent()
	for _, msg := range sent {
		assert.NotEqual(t, mail.SubjectPasswordReset, msg.Subject, "非 active 用户不发重置信")
	}
}

// emailIP 生成不重复的地址串。
func emailIP(n int) string {
	return "10.0.0." + string(rune('1'+n))
}
