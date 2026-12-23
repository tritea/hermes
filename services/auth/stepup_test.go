package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/services"
)

// stepUpCtx 是带客户地址与设备信息的业务 context。
func stepUpCtx() context.Context {
	return contextx.WithUserAgent(contextx.WithIP(context.Background(), "1.2.3.4"), "UA/step-up")
}

// wrongCode 返回一个一定不与真实验证码相同的 6 位码。
func wrongCode(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

// TestStepUp_RequireRequestVerifyAndSlide 覆盖主线：未解锁被守卫拦下，
// 发码 → 正确验证 → 解锁，每次通过守卫滑动续期，到期后重新要求验证。
func TestStepUp_RequireRequestVerifyAndSlide(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	issued := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/step-up")
	sid := sessionIDOf(t, h, issued.AccessToken)
	ctx := stepUpCtx()

	// 未解锁：守卫 403 step_up_required。
	err := h.Svc.RequireStepUp(ctx, issued.User.ID, sid)
	require.Error(t, err)
	e := serviceErr(t, err)
	assert.Equal(t, 403, e.Status)
	assert.Equal(t, model.CodeStepUpRequired, e.Code)

	// 发码：邮件里有 6 位验证码，审计 auth.step_up_requested。
	require.NoError(t, h.Svc.RequestStepUpCode(ctx, issued.User.ID, sid))
	code := h.Mail.LastCode()
	require.Len(t, code, 6)
	var requested model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditAuthStepUpRequested).First(&requested).Error)
	assert.Equal(t, issued.User.ID, requested.UserID)

	// 正确验证：解锁到 now+30m，审计 auth.step_up_verified。
	st, err := h.Svc.VerifyStepUpCode(ctx, issued.User.ID, sid, code, 0)
	require.NoError(t, err)
	assert.True(t, st.Unlocked)
	require.NotNil(t, st.ExpiresAt)
	assert.WithinDuration(t, h.Clock.Now().Add(30*time.Minute), *st.ExpiresAt, time.Second)
	var verified model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditAuthStepUpVerified).First(&verified).Error)

	// 通过守卫：放行并滑动续期。
	require.NoError(t, h.Svc.RequireStepUp(ctx, issued.User.ID, sid))
	h.Clock.Advance(20 * time.Minute)
	require.NoError(t, h.Svc.RequireStepUp(ctx, issued.User.ID, sid))
	var row model.LoginSession
	require.NoError(t, h.DB.Where("id = ?", sid).First(&row).Error)
	require.NotNil(t, row.StepUpVerifiedUntil)
	assert.WithinDuration(t, h.Clock.Now().Add(30*time.Minute), *row.StepUpVerifiedUntil, time.Second,
		"每次通过守卫把到期时间延长到 now+ttl")

	// 到期后立即重新要求验证。
	h.Clock.Advance(31 * time.Minute)
	err = h.Svc.RequireStepUp(ctx, issued.User.ID, sid)
	require.Error(t, err)
	assert.Equal(t, 403, serviceErr(t, err).Status)
}

// TestStepUp_Relock 覆盖主动上锁：解锁后点“立即锁定”，下一次高危操作
// 立刻重新要求验证。
func TestStepUp_Relock(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	issued := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/step-up")
	sid := sessionIDOf(t, h, issued.AccessToken)
	ctx := stepUpCtx()

	require.NoError(t, h.Svc.RequestStepUpCode(ctx, issued.User.ID, sid))
	_, err := h.Svc.VerifyStepUpCode(ctx, issued.User.ID, sid, h.Mail.LastCode(), 0)
	require.NoError(t, err)
	require.NoError(t, h.Svc.RequireStepUp(ctx, issued.User.ID, sid))

	require.NoError(t, h.Svc.RelockStepUp(ctx, issued.User.ID, sid))
	err = h.Svc.RequireStepUp(ctx, issued.User.ID, sid)
	require.Error(t, err)
	assert.Equal(t, 403, serviceErr(t, err).Status)
	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditAuthStepUpRelocked).First(&audit).Error)

	st, err := h.Svc.StepUpStatus(ctx, issued.User.ID, sid)
	require.NoError(t, err)
	assert.True(t, st.Required)
	assert.False(t, st.Unlocked)
}

// TestStepUp_WrongCodeLocksAccount 覆盖连续输错：第 5 次触发锁定、烧毁
// 验证码、发告警邮件；锁定期间发码与验证都返回 429；到期后自动恢复。
func TestStepUp_WrongCodeLocksAccount(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	issued := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/step-up")
	sid := sessionIDOf(t, h, issued.AccessToken)
	ctx := stepUpCtx()

	require.NoError(t, h.Svc.RequestStepUpCode(ctx, issued.User.ID, sid))
	good := h.Mail.LastCode()
	require.Len(t, good, 6)
	h.Mail.Reset()
	bad := wrongCode(good)

	for i := 0; i < 4; i++ {
		_, err := h.Svc.VerifyStepUpCode(ctx, issued.User.ID, sid, bad, 0)
		require.Error(t, err)
		e := serviceErr(t, err)
		assert.Equal(t, 400, e.Status, "第 %d 次错码仍是参数错误", i+1)
		assert.Equal(t, model.CodeValidationFailed, e.Code)
	}
	// 第 5 次：锁定 429 + retry_after。
	_, err := h.Svc.VerifyStepUpCode(ctx, issued.User.ID, sid, bad, 0)
	require.Error(t, err)
	e := serviceErr(t, err)
	assert.Equal(t, 429, e.Status)
	assert.Equal(t, model.CodeStepUpLocked, e.Code)
	assert.Positive(t, e.RetryAfterSeconds())

	// 告警邮件已发出。
	sent := h.Mail.Sent()
	require.NotEmpty(t, sent)
	last := sent[len(sent)-1]
	assert.Equal(t, mail.SubjectStepUpLocked, last.Subject)

	// 账号级锁定状态落库，验证码被烧毁。
	var user model.User
	require.NoError(t, h.DB.Where("id = ?", issued.User.ID).First(&user).Error)
	require.NotNil(t, user.StepUpLockedUntil)
	assert.Equal(t, 5, user.StepUpFailCount)
	var codeRow model.EmailCode
	require.NoError(t, h.DB.Where("user_id = ? AND purpose = ?", issued.User.ID, model.EmailCodePurposeStepUp).
		Order("created_at DESC").First(&codeRow).Error)
	require.NotNil(t, codeRow.ConsumedAt, "达到上限必须烧毁验证码")

	// 锁定期间禁止发码与验证。
	_, err = h.Svc.VerifyStepUpCode(ctx, issued.User.ID, sid, good, 0)
	require.Error(t, err)
	assert.Equal(t, 429, serviceErr(t, err).Status)
	err = h.Svc.RequestStepUpCode(ctx, issued.User.ID, sid)
	require.Error(t, err)
	assert.Equal(t, 429, serviceErr(t, err).Status)

	st, err := h.Svc.StepUpStatus(ctx, issued.User.ID, sid)
	require.NoError(t, err)
	require.NotNil(t, st.LockedUntil)
	assert.Positive(t, st.RetryAfter)

	// 30 分钟后自动恢复：锁定清除、可以重新发码。
	h.Clock.Advance(30*time.Minute + time.Second)
	st, err = h.Svc.StepUpStatus(ctx, issued.User.ID, sid)
	require.NoError(t, err)
	assert.Nil(t, st.LockedUntil)
	assert.Zero(t, st.RetryAfter)
	require.NoError(t, h.Svc.RequestStepUpCode(ctx, issued.User.ID, sid))
}

// TestStepUp_ResendCooldown 覆盖 60 秒发码冷却；冷却按会话落库，服务重启
// 也不会立即重发。
func TestStepUp_ResendCooldown(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	issued := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/step-up")
	sid := sessionIDOf(t, h, issued.AccessToken)
	ctx := stepUpCtx()

	require.NoError(t, h.Svc.RequestStepUpCode(ctx, issued.User.ID, sid))
	err := h.Svc.RequestStepUpCode(ctx, issued.User.ID, sid)
	require.Error(t, err)
	e := serviceErr(t, err)
	assert.Equal(t, 429, e.Status)
	assert.Equal(t, model.CodeRateLimited, e.Code)
	assert.Positive(t, e.RetryAfterSeconds())

	h.Clock.Advance(61 * time.Second)
	require.NoError(t, h.Svc.RequestStepUpCode(ctx, issued.User.ID, sid))
}

// TestStepUp_RefreshKeepsUnlock 覆盖 refresh 轮换：同一登录族内解锁态
// 原样带过去，既不会丢，也不会被延长。
func TestStepUp_RefreshKeepsUnlock(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	issued := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/step-up")
	ctx := stepUpCtx()

	require.NoError(t, h.Svc.RequestStepUpCode(ctx, issued.User.ID, sessionIDOf(t, h, issued.AccessToken)))
	_, err := h.Svc.VerifyStepUpCode(ctx, issued.User.ID, sessionIDOf(t, h, issued.AccessToken), h.Mail.LastCode(), 0)
	require.NoError(t, err)
	before := h.Clock.Now().Add(30 * time.Minute)

	h.Clock.Advance(5 * time.Minute)
	refreshed, err := h.Svc.Refresh(ctx, issued.RefreshToken)
	require.NoError(t, err)
	newSID := sessionIDOf(t, h, refreshed.AccessToken)
	require.NotEqual(t, sessionIDOf(t, h, issued.AccessToken), newSID)

	// 新登录行携带同样的解锁到期时间（不因续期延长）。
	var row model.LoginSession
	require.NoError(t, h.DB.Where("id = ?", newSID).First(&row).Error)
	require.NotNil(t, row.StepUpVerifiedUntil)
	assert.WithinDuration(t, before, *row.StepUpVerifiedUntil, time.Second)
	require.NoError(t, h.Svc.RequireStepUp(ctx, issued.User.ID, newSID))
}

// TestStepUp_PurposeIsolation 是回归测试：注册激活码与二次验证码共存时，
// 按用途查询、消费互不影响——注册流程不会被 step_up 验证码顶掉。
func TestStepUp_PurposeIsolation(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	issued := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/step-up")
	sid := sessionIDOf(t, h, issued.AccessToken)
	ctx := context.Background()
	now := h.Clock.Now()
	hasher := crypto.NewDefaultHasher()
	verifyHash, err := hasher.Hash("111111")
	require.NoError(t, err)
	stepHash, err := hasher.Hash("222222")
	require.NoError(t, err)

	require.NoError(t, h.Users.CreateEmailCode(ctx, &model.EmailCode{
		ID: newID(), UserID: issued.User.ID, CodeHash: verifyHash,
		Purpose: model.EmailCodePurposeVerifyEmail, ExpiresAt: now.Add(time.Hour), CreatedAt: now,
	}))
	require.NoError(t, h.Users.CreateEmailCode(ctx, &model.EmailCode{
		ID: newID(), UserID: issued.User.ID, CodeHash: stepHash,
		Purpose: model.EmailCodePurposeStepUp, LoginSessionID: sid,
		ExpiresAt: now.Add(time.Hour), CreatedAt: now.Add(time.Second),
	}))

	verifyRow, err := h.Users.LatestEmailCodeByUser(ctx, issued.User.ID, model.EmailCodePurposeVerifyEmail)
	require.NoError(t, err)
	assert.Equal(t, model.EmailCodePurposeVerifyEmail, verifyRow.Purpose)
	stepRow, err := h.Users.LatestStepUpCodeOfSession(ctx, issued.User.ID, sid, model.EmailCodePurposeStepUp)
	require.NoError(t, err)
	assert.Equal(t, model.EmailCodePurposeStepUp, stepRow.Purpose)

	// 消费注册码不影响二次验证码，反之亦然。
	consumed, err := h.Users.ConsumeEmailCodeByID(ctx, issued.User.ID, verifyRow.ID, model.EmailCodePurposeStepUp, now)
	require.NoError(t, err)
	assert.False(t, consumed, "用途不符时不能消费")
	consumed, err = h.Users.ConsumeEmailCodeByID(ctx, issued.User.ID, verifyRow.ID, model.EmailCodePurposeVerifyEmail, now)
	require.NoError(t, err)
	assert.True(t, consumed)
	stepRow, err = h.Users.LatestStepUpCodeOfSession(ctx, issued.User.ID, sid, model.EmailCodePurposeStepUp)
	require.NoError(t, err)
	assert.Nil(t, stepRow.ConsumedAt, "注册码的消费不影响二次验证码")
}

// TestStepUp78_RememberDaysWindow 表驱动钉住票 78 的记住档位：验证时勾选
// 1/3/7 天的 until 写入（now+N*24h）、越界收敛（10→7、0/负→现状 30 分钟），
// 落库解锁态与 /status 的 expires_at 都反映记住窗口。
func TestStepUp78_RememberDaysWindow(t *testing.T) {
	cases := []struct {
		name       string
		remember   int
		wantWindow time.Duration // 现状档位是 UnlockTTL=30 分钟
	}{
		{"缺省维持30分钟", 0, 30 * time.Minute},
		{"负数按缺省", -3, 30 * time.Minute},
		{"记住1天", 1, 24 * time.Hour},
		{"记住3天", 3, 72 * time.Hour},
		{"记住7天", 7, 168 * time.Hour},
		{"超过7收敛为7", 10, 168 * time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := start(t)
			h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
			issued := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/step-up")
			sid := sessionIDOf(t, h, issued.AccessToken)
			ctx := stepUpCtx()

			require.NoError(t, h.Svc.RequestStepUpCode(ctx, issued.User.ID, sid))
			st, err := h.Svc.VerifyStepUpCode(ctx, issued.User.ID, sid, h.Mail.LastCode(), tc.remember)
			require.NoError(t, err)
			require.NotNil(t, st.ExpiresAt)
			assert.WithinDuration(t, h.Clock.Now().Add(tc.wantWindow), *st.ExpiresAt, time.Second)

			// 落库的解锁态与 /status 的 expires_at 都按记住窗口写。
			var row model.LoginSession
			require.NoError(t, h.DB.Where("id = ?", sid).First(&row).Error)
			require.NotNil(t, row.StepUpVerifiedUntil)
			assert.WithinDuration(t, h.Clock.Now().Add(tc.wantWindow), *row.StepUpVerifiedUntil, time.Second)
			status, err := h.Svc.StepUpStatus(ctx, issued.User.ID, sid)
			require.NoError(t, err)
			require.NotNil(t, status.ExpiresAt)
			assert.WithinDuration(t, h.Clock.Now().Add(tc.wantWindow), *status.ExpiresAt, time.Second)
		})
	}
}

// TestStepUp78_RenewalOnlyExtends 钉住票 78 的连带缺陷修复：勾选记住 7 天
// 后，通过守卫的高危操作只延长不缩短——解锁态不缩回 now+ttl；记住窗口
// 过期后照常重新要求验证。
func TestStepUp78_RenewalOnlyExtends(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	issued := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/step-up")
	sid := sessionIDOf(t, h, issued.AccessToken)
	ctx := stepUpCtx()

	require.NoError(t, h.Svc.RequestStepUpCode(ctx, issued.User.ID, sid))
	st, err := h.Svc.VerifyStepUpCode(ctx, issued.User.ID, sid, h.Mail.LastCode(), 7)
	require.NoError(t, err)
	require.NotNil(t, st.ExpiresAt)
	remembered := *st.ExpiresAt

	// 闲置 1 小时（早超 30 分钟）后第一次通过守卫：放行，且解锁态不缩水。
	h.Clock.Advance(time.Hour)
	require.NoError(t, h.Svc.RequireStepUp(ctx, issued.User.ID, sid))
	var row model.LoginSession
	require.NoError(t, h.DB.Where("id = ?", sid).First(&row).Error)
	require.NotNil(t, row.StepUpVerifiedUntil)
	assert.WithinDuration(t, remembered, *row.StepUpVerifiedUntil, time.Second,
		"通过守卫只延长不缩短：记住的 7 天窗口原样保留")

	// 记住窗口过期后立即重新要求验证（记住只在本次登录内有效）。
	h.Clock.Advance(168*time.Hour + time.Minute)
	err = h.Svc.RequireStepUp(ctx, issued.User.ID, sid)
	require.Error(t, err)
	assert.Equal(t, 403, serviceErr(t, err).Status)
}

// TestStepUp78_LockOverridesRemember 钉住主动上锁语义不变：记住 N 天不豁免
// 「立即锁定」——清空解锁态后下一次高危操作马上重新要求验证。
func TestStepUp78_LockOverridesRemember(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	issued := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/step-up")
	sid := sessionIDOf(t, h, issued.AccessToken)
	ctx := stepUpCtx()

	require.NoError(t, h.Svc.RequestStepUpCode(ctx, issued.User.ID, sid))
	_, err := h.Svc.VerifyStepUpCode(ctx, issued.User.ID, sid, h.Mail.LastCode(), 7)
	require.NoError(t, err)
	require.NoError(t, h.Svc.RequireStepUp(ctx, issued.User.ID, sid))

	// 主动上锁：记住的窗口被清空。
	require.NoError(t, h.Svc.RelockStepUp(ctx, issued.User.ID, sid))
	err = h.Svc.RequireStepUp(ctx, issued.User.ID, sid)
	require.Error(t, err)
	e := serviceErr(t, err)
	assert.Equal(t, 403, e.Status)
	assert.Equal(t, model.CodeStepUpRequired, e.Code)
	st, err := h.Svc.StepUpStatus(ctx, issued.User.ID, sid)
	require.NoError(t, err)
	assert.False(t, st.Unlocked)
	assert.Nil(t, st.ExpiresAt)
}

// TestStepUp78_ExtendCASInterleaving 确定性模拟守卫延长与主动上锁的交错
// （票 78 审查修复）：延长走 CAS——现值严格小于目标才写、NULL 不匹配。
// (a) 记住 7 天后带过期的较短读值来延长，值不变；(b) lock 清空后守卫的
// 迟到延长写不进去，主动上锁不被撤销；(c) verify 解锁保持无条件写，NULL
// 上照常落解锁态。
func TestStepUp78_ExtendCASInterleaving(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
	issued := mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/step-up")
	sid := sessionIDOf(t, h, issued.AccessToken)
	ctx := stepUpCtx()

	// (a) 记住 7 天后，守卫带着过期的较短读值来延长：值不变。
	require.NoError(t, h.Svc.RequestStepUpCode(ctx, issued.User.ID, sid))
	st, err := h.Svc.VerifyStepUpCode(ctx, issued.User.ID, sid, h.Mail.LastCode(), 7)
	require.NoError(t, err)
	require.NotNil(t, st.ExpiresAt)
	remembered := *st.ExpiresAt
	stale := remembered.Add(-24 * time.Hour)
	require.NoError(t, h.Users.ExtendLoginSessionStepUpVerifiedUntil(ctx, issued.User.ID, sid, stale))
	var row model.LoginSession
	require.NoError(t, h.DB.Where("id = ?", sid).First(&row).Error)
	require.NotNil(t, row.StepUpVerifiedUntil)
	assert.WithinDuration(t, remembered, *row.StepUpVerifiedUntil, time.Second,
		"现值更晚：较短的延长写不进去")

	// (b) lock 清空后守卫的迟到延长：仍为空，403 已返回的锁定不被撤销。
	// 每次断言用新变量回读：GORM 扫 NULL 不会重置旧结构体里的指针。
	require.NoError(t, h.Svc.RelockStepUp(ctx, issued.User.ID, sid))
	require.NoError(t, h.Users.ExtendLoginSessionStepUpVerifiedUntil(ctx, issued.User.ID, sid, h.Clock.Now().Add(30*time.Minute)))
	var relocked model.LoginSession
	require.NoError(t, h.DB.Where("id = ?", sid).First(&relocked).Error)
	assert.Nil(t, relocked.StepUpVerifiedUntil, "NULL 不满足比较条件：迟到的延长写不进去")
	err = h.Svc.RequireStepUp(ctx, issued.User.ID, sid)
	require.Error(t, err, "主动上锁不被迟到的守卫延长撤销")
	assert.Equal(t, 403, serviceErr(t, err).Status)

	// (c) verify 在 NULL 上写入成功：重新验证后解锁态照常落库（先滑过
	// 发码冷却）。
	h.Clock.Advance(61 * time.Second)
	require.NoError(t, h.Svc.RequestStepUpCode(ctx, issued.User.ID, sid))
	st, err = h.Svc.VerifyStepUpCode(ctx, issued.User.ID, sid, h.Mail.LastCode(), 0)
	require.NoError(t, err)
	require.NotNil(t, st.ExpiresAt)
	var reverified model.LoginSession
	require.NoError(t, h.DB.Where("id = ?", sid).First(&reverified).Error)
	require.NotNil(t, reverified.StepUpVerifiedUntil)
	assert.WithinDuration(t, h.Clock.Now().Add(30*time.Minute), *reverified.StepUpVerifiedUntil, time.Second)
}

// serviceErr 取出业务错误；err 必须是 *services.Error。
func serviceErr(t *testing.T, err error) *services.Error {
	t.Helper()
	require.Error(t, err)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	return e
}
