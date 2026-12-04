package account_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	servicesaccount "git.podcode.net/podcode/hermes/services/account"
)

// TestRegister_HappyPath 登记待验证用户：状态 pending、默认设置、验证码、邮件与审计。
func TestRegister_HappyPath(t *testing.T) {
	h := start(t)
	bootstrap(t, h, "root@example.com")
	ctx := contextx.WithIP(context.Background(), "1.2.3.4")
	err := h.Svc.Register(ctx, servicesaccount.RegisterInput{
		Email: "New@Example.Com ", Password: "pw-12345678",
	})
	require.NoError(t, err)

	var user model.User
	require.NoError(t, h.DB.Where("email = ?", "new@example.com").First(&user).Error, "邮箱归一化为小写")
	assert.Equal(t, model.UserStatusPending, user.Status)
	assert.Equal(t, model.UserRoleUser, user.Role)

	var settings model.UserSettings
	require.NoError(t, h.DB.Where("user_id = ?", user.ID).First(&settings).Error, "注册创建默认设置")
	assert.Equal(t, "zh-CN", settings.Locale)

	var code model.EmailCode
	require.NoError(t, h.DB.Where("user_id = ?", user.ID).First(&code).Error)
	assert.Nil(t, code.ConsumedAt)
	// 假时钟从 2026-01-01 起步：有效期应恰为 30 分钟后。
	assert.WithinDuration(t,
		time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC), code.ExpiresAt, time.Minute)

	require.Equal(t, 1, len(h.Mail.Sent()), "应发出一封验证码邮件")
	sent, ok := h.Mail.Last()
	require.True(t, ok)
	assert.Equal(t, "new@example.com", sent.To)

	var audit model.AuditEntry
	require.NoError(t, h.DB.Where("action = ?", model.AuditUserRegister).First(&audit).Error)
	assert.Equal(t, user.ID, audit.TargetID)
	assert.Equal(t, "1.2.3.4", audit.IP)
}

// TestRegister_DuplicateEmail_IsSilentlyAccepted 恒定回应：重复注册不报错、不发信、不写库。
func TestRegister_DuplicateEmail_IsSilentlyAccepted(t *testing.T) {
	h := start(t)
	bootstrap(t, h, "root@example.com")
	ctx := contextx.WithIP(context.Background(), "1.2.3.4")
	in := servicesaccount.RegisterInput{Email: "u@example.com", Password: "pw-12345678"}
	require.NoError(t, h.Svc.Register(ctx, in))
	require.NoError(t, h.Svc.Register(ctx, in), "重复注册同样成功（恒定回应）")
	assert.Len(t, h.Mail.Sent(), 1, "不发第二封邮件")

	var count int64
	require.NoError(t, h.DB.Model(&model.User{}).Where("email = ?", "u@example.com").Count(&count).Error)
	assert.Equal(t, int64(1), count, "不建第二个用户")
}

// TestRegister_RateLimitsPerIP 每地址每小时 5 次。
func TestRegister_RateLimitsPerIP(t *testing.T) {
	h := start(t)
	bootstrap(t, h, "root@example.com")
	ctx := contextx.WithIP(context.Background(), "9.9.9.9")
	for i := 0; i < 5; i++ {
		in := servicesaccount.RegisterInput{
			Email: emailAt(i), Password: "pw-12345678",
		}
		require.NoError(t, h.Svc.Register(ctx, in), "第 %d 次应放行", i+1)
	}
	err := h.Svc.Register(ctx, servicesaccount.RegisterInput{
		Email: emailAt(99), Password: "pw-12345678",
	})
	requireRateLimited(t, err, "第 6 次必须 429")

	// 另一个地址不受影响。
	require.NoError(t, h.Svc.Register(contextx.WithIP(ctx, "8.8.8.8"), servicesaccount.RegisterInput{
		Email: emailAt(98), Password: "pw-12345678",
	}))
}

// TestRegister_ValidatesInput 参数校验：邮箱格式、口令长度、口令不与邮箱相同。
func TestRegister_ValidatesInput(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	cases := []struct {
		name      string
		email     string
		password  string
		wantField string
		wantRule  string
	}{
		{"bad email", "not-an-email", "pw-12345678", "email", "email"},
		{"short password", "u@example.com", "short", "password", "min"},
		{"password equals email", "u@example.com", "u@example.com", "password", "ne_email"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := h.Svc.Register(ctx, servicesaccount.RegisterInput{
				Email: tc.email, Password: tc.password,
			})
			requireValidation(t, err, tc.wantField, tc.wantRule)
		})
	}
}

// TestRegister_ClosedUntilFirstUserExists 第一个用户存在之前注册保持关闭。
func TestRegister_ClosedUntilFirstUserExists(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	err := h.Svc.Register(ctx, servicesaccount.RegisterInput{
		Email: "first@example.com", Password: "pw-12345678",
	})
	require.Equal(t, 403, statusOf(t, err), "空库注册必须 403")
	require.Equal(t, model.CodeRegistrationClosed, codeOf(t, err))
	assert.Empty(t, h.Mail.Sent(), "关闭时不发信")

	// 管理员建好第一个用户后注册开放（命令行同一份业务）。
	_, err = h.Svc.CreateVerifiedUser(ctx, "root@example.com", "pw-12345678", model.UserRoleAdmin)
	require.NoError(t, err)
	require.NoError(t, h.Svc.Register(ctx, servicesaccount.RegisterInput{
		Email: "second@example.com", Password: "pw-12345678",
	}), "有用户之后注册开放")
}

// TestRegister_MailFailureDoesNotChangeResponse 发信失败只进日志：注册照常 202。
func TestRegister_MailFailureDoesNotChangeResponse(t *testing.T) {
	h := startWithFailingMail(t)
	bootstrap(t, h, "root@example.com")
	err := h.Svc.Register(context.Background(), servicesaccount.RegisterInput{
		Email: "u@example.com", Password: "pw-12345678",
	})
	require.NoError(t, err, "发信失败不得让注册失败")

	// 重发与找回同样恒定。
	h.Clock.Advance(time.Minute + time.Second)
	require.NoError(t, h.Svc.ResendCode(context.Background(), servicesaccount.ResendInput{Email: "u@example.com"}))
	_, err = h.Svc.CreateVerifiedUser(context.Background(), "v@example.com", "pw-12345678", "user")
	require.NoError(t, err)
	require.NoError(t, h.Svc.ForgotPassword(context.Background(), servicesaccount.ForgotInput{Email: "v@example.com"}))
}

// TestRegister_EmptyIPSharesOneBucket context 里没有 IP 时按未知来源处理：
// 限流键退化为 "register:ip:"（pkg/contextx 的约定），所有未知来源共用
// 同一个桶——5 次放行后第 6 次 429，与“同一个地址”的行为一致。
func TestRegister_EmptyIPSharesOneBucket(t *testing.T) {
	h := start(t)
	bootstrap(t, h, "root@example.com")
	ctx := context.Background() // 不带 IP：未知来源
	for i := 0; i < servicesaccount.RegisterPerIPPerHour; i++ {
		in := servicesaccount.RegisterInput{
			Email: emailAt(i), Password: "pw-12345678",
		}
		require.NoError(t, h.Svc.Register(ctx, in), "第 %d 次应放行", i+1)
	}
	err := h.Svc.Register(ctx, servicesaccount.RegisterInput{
		Email: emailAt(99), Password: "pw-12345678",
	})
	requireRateLimited(t, err, "空 IP 共享同一个桶：第 6 次必须 429")
}
