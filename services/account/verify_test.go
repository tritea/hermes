package account_test

import (
	"context"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
	servicesaccount "git.podcode.net/podcode/hermes/services/account"
)

// verifyIn 拼 VerifyInput。
func verifyIn(email, code string) servicesaccount.VerifyInput {
	return servicesaccount.VerifyInput{Email: email, Code: code}
}

// pendingUser 引导后注册一个待验证用户，取出假渠道截获的验证码。
func pendingUser(t *testing.T, h *harness, email string) string {
	t.Helper()
	bootstrap(t, h, "root@example.com")
	registerT(t, h, email, "pw-12345678", "1.2.3.4")
	code := h.Mail.LastCode()
	require.Len(t, code, 6, "假渠道应截获 6 位验证码")
	return code
}

func TestVerifyEmail_HappyPath(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	email := "u@example.com"
	code := pendingUser(t, h, email)

	issued, err := h.Svc.VerifyEmail(ctx, verifyIn(email, code))
	require.NoError(t, err)

	var user model.User
	require.NoError(t, h.DB.Where("email = ?", email).First(&user).Error)
	assert.Equal(t, model.UserStatusActive, user.Status, "验证后激活")
	require.NotNil(t, user.EmailVerifiedAt, "记录验证时间")

	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditUserVerifyEmail).First(&audit).Error)
	assert.Equal(t, user.ID, audit.TargetID)

	// 直接登录：令牌可校验，登录记录落库。
	var claims jwt.MapClaims
	_, err = jwt.ParseWithClaims(issued.AccessToken, &claims, func(*jwt.Token) (any, error) {
		return []byte("test-secret-0123456789abcdef0123456789abcdef"), nil
	}, jwt.WithTimeFunc(h.Clock.Now)) // 令牌按假时钟签发，校验用同一时钟
	require.NoError(t, err)
	assert.Equal(t, user.ID, claims["uid"])
	sid, _ := claims["sid"].(string)
	require.NotEmpty(t, sid, "Access Token 必须带登录 ID")

	var session model.LoginSession
	require.NoError(t, h.DB.Where("id = ?", sid).First(&session).Error)
	assert.Equal(t, user.ID, session.UserID)
	assert.NotEmpty(t, session.RefreshHash)

	assert.Equal(t, user.ID, issued.User.ID)
	assert.Equal(t, "zh-CN", issued.Settings.Locale, "用户视图带设置")
	assert.Positive(t, issued.ExpiresIn)
	assert.NotEmpty(t, issued.RefreshToken)
}

func TestVerifyEmail_WrongCode(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	email := "u@example.com"
	code := pendingUser(t, h, email)

	_, err := h.Svc.VerifyEmail(ctx, verifyIn(email, "000000"))
	e := svcErr(t, err)
	assert.Equal(t, 400, e.Status)
	assert.Contains(t, e.Message, "验证码不正确", "错码给明确提示")

	var row model.EmailCode
	require.NoError(t, h.DB.Where("user_id = ?", userIDOf(t, h, email)).First(&row).Error)
	assert.Equal(t, 1, row.Attempts, "错码记一次尝试")

	// 未满 5 次时，正确的验证码仍然可用。
	_, err = h.Svc.VerifyEmail(ctx, verifyIn(email, code))
	require.NoError(t, err)
}

func TestVerifyEmail_FiveAttemptsBurnsTheCode(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	email := "u@example.com"
	code := pendingUser(t, h, email)

	var lastErr error
	for i := 0; i < 5; i++ {
		_, lastErr = h.Svc.VerifyEmail(ctx, verifyIn(email, "000000"))
		require.Error(t, lastErr, "第 %d 次错码应失败", i+1)
	}
	// 第 5 次错码本身就提示尝试过多。
	e := svcErr(t, lastErr)
	assert.Contains(t, e.Message, "错误次数过多")

	// 之后连错码的提示都变成“已使用”：码已经烧掉。
	_, err := h.Svc.VerifyEmail(ctx, verifyIn(email, "000000"))
	e = svcErr(t, err)
	assert.Contains(t, e.Message, "已使用")

	// 验证码已烧掉：正确的验证码也不能再用了。
	var row model.EmailCode
	require.NoError(t, h.DB.Where("user_id = ?", userIDOf(t, h, email)).First(&row).Error)
	require.NotNil(t, row.ConsumedAt, "验证码应被作废")
	_, err = h.Svc.VerifyEmail(ctx, verifyIn(email, code))
	require.Error(t, err)
}

func TestVerifyEmail_ExpiredCode(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	email := "u@example.com"
	code := pendingUser(t, h, email)
	h.Clock.Advance(31 * time.Minute)

	_, err := h.Svc.VerifyEmail(ctx, verifyIn(email, code))
	e := svcErr(t, err)
	assert.Equal(t, 400, e.Status)
	assert.Contains(t, e.Message, "已过期")
}

func TestVerifyEmail_ReusedCodeMeansConflict(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	email := "u@example.com"
	code := pendingUser(t, h, email)

	_, err := h.Svc.VerifyEmail(ctx, verifyIn(email, code))
	require.NoError(t, err)

	// 已激活的用户再验证：状态优先，409 conflict。
	_, err = h.Svc.VerifyEmail(ctx, verifyIn(email, code))
	assert.Equal(t, 409, statusOf(t, err))
	assert.Equal(t, model.CodeConflict, codeOf(t, err))
}

func TestVerifyEmail_ResendMakesOldCodeUsed(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	email := "u@example.com"
	oldCode := pendingUser(t, h, email)

	h.Clock.Advance(time.Minute)
	require.NoError(t, h.Svc.ResendCode(ctx, servicesaccount.ResendInput{Email: email}))
	newCode := h.Mail.LastCode()
	require.NotEmpty(t, newCode)
	require.NotEqual(t, oldCode, newCode, "重发产生新验证码")

	// 校验只认最近一条验证码：旧码相对新码是错码，同样被拒绝。
	_, err := h.Svc.VerifyEmail(ctx, verifyIn(email, oldCode))
	e := svcErr(t, err)
	assert.Contains(t, e.Message, "验证码不正确", "旧码不再有效")

	// 且旧码已带消费标记，无法被再次顶上。
	var oldRow model.EmailCode
	require.NoError(t, h.DB.Where("user_id = ? AND attempts = 0", userIDOf(t, h, email)).
		Order("created_at ASC").First(&oldRow).Error)
	require.NotNil(t, oldRow.ConsumedAt, "旧码应带消费标记")

	_, err = h.Svc.VerifyEmail(ctx, verifyIn(email, newCode))
	require.NoError(t, err, "新码可用")
}

func TestVerifyEmail_UnknownEmailIsIndistinguishable(t *testing.T) {
	h := start(t)
	bootstrap(t, h, "root@example.com")
	_, err := h.Svc.VerifyEmail(context.Background(), verifyIn("nobody@example.com", "123456"))
	e := svcErr(t, err)
	assert.Equal(t, 400, e.Status)
	assert.Contains(t, e.Message, "验证码不正确或已过期")
}

func TestVerifyEmail_DisabledUser(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	email := "u@example.com"
	code := pendingUser(t, h, email)
	disableUser(t, h, email)

	_, err := h.Svc.VerifyEmail(ctx, verifyIn(email, code))
	assert.Equal(t, 401, statusOf(t, err))
	assert.Equal(t, model.CodeAccountDisabled, codeOf(t, err))
}

func TestVerifyEmail_EmptyCode(t *testing.T) {
	h := start(t)
	bootstrap(t, h, "root@example.com")
	registerT(t, h, "u@example.com", "pw-12345678", "1.2.3.4")
	_, err := h.Svc.VerifyEmail(context.Background(), verifyIn("u@example.com", ""))
	requireValidation(t, err, "code", "required")
}

// userIDOf 查用户的 ID。
func userIDOf(t *testing.T, h *harness, email string) string {
	t.Helper()
	var user model.User
	require.NoError(t, h.DB.Where("email = ?", email).First(&user).Error)
	return user.ID
}

// disableUser 直接改库停用用户（模拟管理员已操作的状态）。
func disableUser(t *testing.T, h *harness, email string) {
	t.Helper()
	require.NoError(t, h.DB.Model(&model.User{}).Where("email = ?", email).
		Update("status", model.UserStatusDisabled).Error)
}

// TestVerifyEmail_CorruptHashIsInternalError 散列记录损坏按内部错误处理，
// 不泄露任何细节，也不消费验证码。
func TestVerifyEmail_CorruptHashIsInternalError(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	email := "u@example.com"
	pendingUser(t, h, email)

	require.NoError(t, h.DB.Model(&model.EmailCode{}).
		Where("user_id = ?", userIDOf(t, h, email)).
		Update("code_hash", "not-a-valid-phc-string").Error)

	_, err := h.Svc.VerifyEmail(ctx, verifyIn(email, "123456"))
	require.Error(t, err)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 500, e.Status)
	assert.Equal(t, model.CodeInternal, e.Code)
}

// TestVerifyEmail_LoginFailureRollsEverythingBack 登录发行失败时，
// 整个事务回滚：用户仍是 pending、验证码未被消费。
func TestVerifyEmail_LoginFailureRollsEverythingBack(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	email := "u@example.com"
	code := pendingUser(t, h, email)

	// 拔掉设置行：IssueLogin 取不到设置必然失败。
	require.NoError(t, h.DB.Where("user_id = ?", userIDOf(t, h, email)).
		Delete(&model.UserSettings{}).Error)

	_, err := h.Svc.VerifyEmail(ctx, verifyIn(email, code))
	require.Error(t, err)

	var user model.User
	require.NoError(t, h.DB.Where("email = ?", email).First(&user).Error)
	assert.Equal(t, model.UserStatusPending, user.Status, "激活必须随事务回滚")

	var codeRow model.EmailCode
	require.NoError(t, h.DB.Where("user_id = ?", user.ID).First(&codeRow).Error)
	assert.Nil(t, codeRow.ConsumedAt, "验证码消费必须随事务回滚")
	assert.Zero(t, auditCount(t, h, model.AuditUserVerifyEmail), "审计也随事务回滚")
}

// auditCount 查审计表行数（与 transports 黑盒同名工具）。
func auditCount(t *testing.T, h *harness, action string) int64 {
	t.Helper()
	var count int64
	require.NoError(t, h.DB.Model(&model.AuditEntry{}).Where("action = ?", action).Count(&count).Error)
	return count
}
