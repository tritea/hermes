package account_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/services"
	servicesaccount "git.podcode.net/podcode/hermes/services/account"
	servicesauth "git.podcode.net/podcode/hermes/services/auth"
)

// resetTokenOf \xe4\xbb\x8e\xe9\x82\xae\xe4\xbb\xb6\xe9\x93\xbe\xe6\x8e\xa5\xe9\x87\x8c\xe6\x88\xaa\xe5\x87\xba\xe4\xbb\xa4\xe7\x89\x8c\xe6\x98\x8e\xe6\x96\x87\xe3\x80\x82
func resetTokenOf(t *testing.T, body string) string {
	t.Helper()
	marker := "#token="
	i := strings.Index(body, marker)
	require.GreaterOrEqual(t, i, 0, "\xe9\x82\xae\xe4\xbb\xb6\xe5\xbf\x85\xe9\xa1\xbb\xe5\xb8\xa6\xe9\x87\x8d\xe7\xbd\xae\xe9\x93\xbe\xe6\x8e\xa5")
	token := body[i+len(marker):]
	if j := strings.IndexAny(token, " \t\r\n"); j >= 0 {
		token = token[:j]
	}
	return token
}

func TestResetPassword_FullFlow(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	email := activeUser(t, h, "u@example.com")

	// 先登录两次（两个设备），重置后它们必须全部下线。
	phone, err := h.Auth.Login(ctx, servicesauth.LoginInput{Email: email, Password: "pw-12345678"})
	require.NoError(t, err)
	desktop, err := h.Auth.Login(ctx, servicesauth.LoginInput{Email: email, Password: "pw-12345678"})
	require.NoError(t, err)

	require.NoError(t, h.Svc.ForgotPassword(ctxIP("7.7.7.7"), servicesaccount.ForgotInput{Email: email}))
	sent, ok := h.Mail.Last()
	require.True(t, ok)
	token := resetTokenOf(t, sent.Body)

	require.NoError(t, h.Svc.ResetPassword(contextx.WithIP(ctx, "9.9.9.9"), servicesaccount.ResetInput{Token: token, NewPassword: "brand-new-pw-1"}))

	// 全部登录下线。
	var e *services.Error
	_, _, err = h.Auth.Authenticate(ctx, phone.AccessToken)
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)
	_, _, err = h.Auth.Authenticate(ctx, desktop.AccessToken)
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)

	// 旧口令失效，新口令能登录；登录记录带 password_reset 吊销原因。
	_, err = h.Auth.Login(ctx, servicesauth.LoginInput{Email: email, Password: "pw-12345678"})
	require.ErrorAs(t, err, &e)
	assert.Equal(t, model.CodeInvalidCredentials, e.Code)
	_, err = h.Auth.Login(ctx, servicesauth.LoginInput{Email: email, Password: "brand-new-pw-1"})
	require.NoError(t, err)

	var row model.LoginSession
	require.NoError(t, h.DB.Where("user_id = ? AND revoke_reason = ?", userIDOf(t, h, email), model.SessionRevokePasswordReset).First(&row).Error)

	// 审计 auth.password_reset。
	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditAuthPasswordReset).First(&audit).Error)
	assert.Equal(t, userIDOf(t, h, email), audit.UserID)
	assert.Equal(t, "9.9.9.9", audit.IP)
}

func TestResetPassword_TokenIsSingleUse(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	email := activeUser(t, h, "u@example.com")
	require.NoError(t, h.Svc.ForgotPassword(ctxIP("7.7.7.7"), servicesaccount.ForgotInput{Email: email}))
	sent, ok := h.Mail.Last()
	require.True(t, ok)
	token := resetTokenOf(t, sent.Body)

	require.NoError(t, h.Svc.ResetPassword(contextx.WithIP(ctx, "9.9.9.9"), servicesaccount.ResetInput{Token: token, NewPassword: "brand-new-pw-1"}))

	// 同一令牌第二次用：拒绝。
	err := h.Svc.ResetPassword(ctx, servicesaccount.ResetInput{Token: token, NewPassword: "another-pw-123"})
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 400, e.Status)
	assert.Equal(t, model.CodeValidationFailed, e.Code)

	// 库里的令牌已消费。
	var reset model.PasswordReset
	require.NoError(t, h.DB.Where("user_id = ?", userIDOf(t, h, email)).First(&reset).Error)
	require.NotNil(t, reset.ConsumedAt)
}

func TestResetPassword_RejectsBadTokens(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	email := activeUser(t, h, "u@example.com")

	// 乱造的令牌：400，恒定说明。
	err := h.Svc.ResetPassword(ctx, servicesaccount.ResetInput{Token: "not-a-token", NewPassword: "brand-new-pw-1"})
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 400, e.Status)
	assert.Equal(t, model.CodeValidationFailed, e.Code)

	// 过期令牌（30 分钟窗口走完）：同一个 400。
	require.NoError(t, h.Svc.ForgotPassword(ctxIP("7.7.7.7"), servicesaccount.ForgotInput{Email: email}))
	sent, ok := h.Mail.Last()
	require.True(t, ok)
	expired := resetTokenOf(t, sent.Body)
	h.Clock.Advance(31 * time.Minute)
	err = h.Svc.ResetPassword(ctx, servicesaccount.ResetInput{Token: expired, NewPassword: "brand-new-pw-1"})
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 400, e.Status)

	// 未消费但过期的令牌：库里没有 consumed_at，只是过了有效期。
	var reset model.PasswordReset
	require.NoError(t, h.DB.Where("user_id = ?", userIDOf(t, h, email)).First(&reset).Error)
	assert.Nil(t, reset.ConsumedAt)
}

func TestResetPassword_RejectsWeakPassword(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	email := activeUser(t, h, "u@example.com")
	require.NoError(t, h.Svc.ForgotPassword(ctxIP("7.7.7.7"), servicesaccount.ForgotInput{Email: email}))
	sent, ok := h.Mail.Last()
	require.True(t, ok)
	token := resetTokenOf(t, sent.Body)

	err := h.Svc.ResetPassword(ctx, servicesaccount.ResetInput{Token: token, NewPassword: "u@example.com"})
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 400, e.Status)

	// 无效口令不消费令牌：换一个合法口令仍能用同一令牌重置。
	require.NoError(t, h.Svc.ResetPassword(contextx.WithIP(ctx, "9.9.9.9"), servicesaccount.ResetInput{Token: token, NewPassword: "brand-new-pw-1"}))
}

func TestResetPassword_BranchGuards(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	email := activeUser(t, h, "u@example.com")

	// 空令牌：字段校验。
	err := h.Svc.ResetPassword(ctx, servicesaccount.ResetInput{Token: "", NewPassword: "brand-new-pw-1"})
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 400, e.Status)

	// 已被并发消费的令牌：事务里的条件消费拦下。
	require.NoError(t, h.Svc.ForgotPassword(ctxIP("7.7.7.7"), servicesaccount.ForgotInput{Email: email}))
	sent, ok := h.Mail.Last()
	require.True(t, ok)
	token := resetTokenOf(t, sent.Body)
	uid := userIDOf(t, h, email)
	var row model.PasswordReset
	require.NoError(t, h.DB.Where("user_id = ?", uid).First(&row).Error)
	require.NoError(t, h.DB.Model(&model.PasswordReset{}).Where("id = ? AND user_id = ? AND consumed_at IS NULL", row.ID, uid).Update("consumed_at", h.Clock.Now()).Error)
	err = h.Svc.ResetPassword(ctx, servicesaccount.ResetInput{Token: token, NewPassword: "brand-new-pw-1"})
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 400, e.Status)

	// 属主已停用：令牌即使有效也拦下。
	require.NoError(t, h.Svc.ForgotPassword(ctxIP("7.7.7.7"), servicesaccount.ForgotInput{Email: email}))
	sent, ok = h.Mail.Last()
	require.True(t, ok)
	token = resetTokenOf(t, sent.Body)
	require.NoError(t, h.DB.Model(&model.User{}).Where("id = ?", uid).Updates(map[string]any{"status": model.UserStatusDisabled, "updated_at": h.Clock.Now()}).Error)
	err = h.Svc.ResetPassword(ctx, servicesaccount.ResetInput{Token: token, NewPassword: "brand-new-pw-1"})
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 400, e.Status)
}
