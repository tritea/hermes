package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/services"
	servicesauth "git.podcode.net/podcode/hermes/services/auth"
)

// loginAs 登录并返回结果：浏览器标识区分设备。客户地址与浏览器
// 标识同时写进 context（pkg/contextx），模拟传输层入口的行为。
func loginAs(t *testing.T, h *harness, email, password, ip, ua string) (model.IssuedLogin, error) {
	t.Helper()
	ctx := contextx.WithUserAgent(contextx.WithIP(context.Background(), ip), ua)
	return h.Svc.Login(ctx, servicesauth.LoginInput{Email: email, Password: password})
}

// mustLoginAs 登录并断言成功。
func mustLoginAs(t *testing.T, h *harness, email, password, ip, ua string) model.IssuedLogin {
	t.Helper()
	issued, err := loginAs(t, h, email, password, ip, ua)
	require.NoError(t, err)
	return issued
}

func TestRefresh_RotatesTokens(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	first := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/1")

	// 续期：拿到新令牌对，expires_in 与登录一致。
	refreshCtx := contextx.WithUserAgent(contextx.WithIP(context.Background(), "1.2.3.4"), "UA/1")
	second, err := h.Svc.Refresh(refreshCtx, first.RefreshToken)
	require.NoError(t, err)
	assert.NotEqual(t, first.RefreshToken, second.RefreshToken, "续期必须轮换 refresh token")
	assert.NotEqual(t, first.AccessToken, second.AccessToken)
	assert.InDelta(t, int64(7200), second.ExpiresIn, 1)
	assert.Equal(t, "u@example.com", second.User.Email)
	assert.Equal(t, "zh-CN", second.Settings.Locale)

	// 旧记录带轮换原因吊销；新记录同一族，有效期从现在重新起算（30 天滑动）。
	var sessions []model.LoginSession
	require.NoError(t, h.DB.Where("user_id = ?", second.User.ID).Order("created_at ASC").Find(&sessions).Error)
	require.Len(t, sessions, 2, "轮换落新行，旧行保留供重放检测")
	require.NotNil(t, sessions[0].RevokedAt)
	assert.Equal(t, model.SessionRevokeRotated, sessions[0].RevokeReason)
	assert.Nil(t, sessions[1].RevokedAt)
	assert.Equal(t, sessions[0].FamilyID, sessions[1].FamilyID, "同属一个登录族")
	assert.Equal(t, sessions[0].CreatedAt, sessions[1].CreatedAt, "created_at 沿用登录时间")
	assert.Equal(t, "1.2.3.4", sessions[1].IP, "轮换记录的客户地址来自 context")
	assert.Equal(t, "UA/1", sessions[1].UserAgent, "轮换记录的浏览器标识来自 context")
	assert.WithinDuration(t, h.Clock.Now().Add(720*time.Hour), sessions[1].ExpiresAt, time.Second)

	// 新 refresh token 能再续一次（30 天滑动窗口向前推）。
	h.Clock.Advance(time.Hour)
	third, err := h.Svc.Refresh(context.Background(), second.RefreshToken)
	require.NoError(t, err)
	assert.NotEqual(t, second.RefreshToken, third.RefreshToken)
}

func TestRefresh_ReplayRevokesFamily(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	first := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/1")
	second, err := h.Svc.Refresh(context.Background(), first.RefreshToken)
	require.NoError(t, err)

	// 重放旧 refresh token：请求本身被拒。
	_, err = h.Svc.Refresh(contextx.WithIP(context.Background(), "5.6.7.8"), first.RefreshToken)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)
	assert.Equal(t, model.CodeUnauthorized, e.Code)

	// 整个登录族下线：族里没有还活着的登录，当前那条带重放原因吊销。
	var family []model.LoginSession
	require.NoError(t, h.DB.Where("user_id = ?", second.User.ID).Order("created_at ASC").Find(&family).Error)
	require.Len(t, family, 2)
	require.NotNil(t, family[1].RevokedAt, "族里的当前登录必须吊销")
	assert.Equal(t, model.SessionRevokeRefreshReuse, family[1].RevokeReason)
	_, err = h.Svc.Refresh(context.Background(), second.RefreshToken)
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)

	// 审计：auth.refresh_reuse 带族与被重放的会话。
	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditAuthRefreshReuse).First(&audit).Error)
	assert.Equal(t, second.User.ID, audit.UserID)
	assert.Equal(t, "5.6.7.8", audit.IP)
	assert.NotEmpty(t, audit.Meta["family_id"])
	assert.NotEmpty(t, audit.Meta["session_id"])

	// 邮件提醒已发出。
	sent, ok := h.Mail.Last()
	require.True(t, ok)
	assert.Equal(t, mail.SubjectRefreshReuse, sent.Subject)
	assert.Equal(t, "u@example.com", sent.To)
}

func TestRefresh_UnknownOrExpiredRejected(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)

	// 乱造的 token：按散列查不到，401。
	var e *services.Error
	_, err := h.Svc.Refresh(context.Background(), "not-a-token")
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)

	// 空串：validation_failed。
	_, err = h.Svc.Refresh(context.Background(), "")
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 400, e.Status)

	// 30 天没续期：整条登录过期，401。
	first := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/1")
	h.Clock.Advance(720*time.Hour + time.Minute)
	_, err = h.Svc.Refresh(context.Background(), first.RefreshToken)
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)
}

func TestRefresh_RejectsDisabledUser(t *testing.T) {
	h := start(t)
	id := h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	first := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/1")

	require.NoError(t, h.Users.SetUserStatusByID(context.Background(), id, model.UserStatusDisabled, h.Clock.Now()))
	var e *services.Error
	_, err := h.Svc.Refresh(context.Background(), first.RefreshToken)
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)
	assert.Equal(t, model.CodeAccountDisabled, e.Code)
}

func TestRefresh_MultiDeviceIndependent(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	phone := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "phone/1")
	desktop := mustLoginAs(t, h, "u@example.com", "pw-12345678", "5.6.7.8", "desktop/1")

	// 手机续期不影响电脑：电脑的 refresh token 仍有效，access token 也仍有效。
	_, err := h.Svc.Refresh(context.Background(), phone.RefreshToken)
	require.NoError(t, err)
	_, _, err = h.Svc.Authenticate(context.Background(), desktop.AccessToken)
	require.NoError(t, err)
	phone2, err := h.Svc.Refresh(context.Background(), desktop.RefreshToken)
	require.NoError(t, err)
	assert.NotEqual(t, phone.RefreshToken, phone2.RefreshToken)
}
