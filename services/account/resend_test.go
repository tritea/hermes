package account_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	servicesaccount "git.podcode.net/podcode/hermes/services/account"
)

func TestResendCode_CooldownIsSixtySeconds(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	bootstrap(t, h, "root@example.com")
	registerT(t, h, "u@example.com", "pw-12345678", "1.2.3.4")
	require.Equal(t, 1, len(h.Mail.Sent()), "注册先发一封")

	// 第一次重发放行并发信。
	require.NoError(t, h.Svc.ResendCode(ctx, servicesaccount.ResendInput{Email: "u@example.com"}))
	assert.Len(t, h.Mail.Sent(), 2, "重发应发出第二封")

	// 立即再发：冷却中，429。
	err := h.Svc.ResendCode(ctx, servicesaccount.ResendInput{Email: "u@example.com"})
	requireRateLimited(t, err, "60 秒内重发必须 429")
	assert.Len(t, h.Mail.Sent(), 2, "冷却中不发信")

	// 推进 61 秒后可以重发。
	h.Clock.Advance(time.Minute + time.Second)
	require.NoError(t, h.Svc.ResendCode(ctx, servicesaccount.ResendInput{Email: "u@example.com"}))
	assert.Len(t, h.Mail.Sent(), 3, "冷却过后应发出第三封")
}

func TestResendCode_DailyCap(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	bootstrap(t, h, "root@example.com")
	registerT(t, h, "u@example.com", "pw-12345678", "1.2.3.4")
	sent := len(h.Mail.Sent())

	// 每天 5 次：五次重发都放行（逐次推进过冷却）。
	for i := 0; i < 5; i++ {
		h.Clock.Advance(time.Minute + time.Second)
		require.NoError(t, h.Svc.ResendCode(ctx, servicesaccount.ResendInput{Email: "u@example.com"}),
			"第 %d 次重发应放行", i+1)
	}
	assert.Equal(t, sent+5, len(h.Mail.Sent()))

	// 第 6 次重发：达到每天 5 次上限。
	h.Clock.Advance(time.Minute + time.Second)
	err := h.Svc.ResendCode(ctx, servicesaccount.ResendInput{Email: "u@example.com"})
	requireRateLimited(t, err, "超过每天 5 次必须 429")

	// 24 小时滑走后额度恢复。
	h.Clock.Advance(24 * time.Hour)
	require.NoError(t, h.Svc.ResendCode(ctx, servicesaccount.ResendInput{Email: "u@example.com"}),
		"滑走一天后恢复额度")
}

func TestResendCode_UnknownAndNonPendingAreConstant(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	bootstrap(t, h, "root@example.com")
	registerT(t, h, "u@example.com", "pw-12345678", "1.2.3.4")

	// 未知邮箱：202 语义的 nil，不发信（但消耗同样的限流配额）。
	require.NoError(t, h.Svc.ResendCode(ctx, servicesaccount.ResendInput{Email: "ghost@example.com"}))
	assert.Len(t, h.Mail.Sent(), 1, "未知邮箱不发信")

	// 已激活的用户：同样 nil，不发信。
	code := h.Mail.LastCode()
	_, err := h.Svc.VerifyEmail(ctx, verifyIn("u@example.com", code))
	require.NoError(t, err)
	require.NoError(t, h.Svc.ResendCode(ctx, servicesaccount.ResendInput{Email: "u@example.com"}))
	assert.Len(t, h.Mail.Sent(), 1, "已激活用户不发验证码邮件")
}

func TestResendCode_InvalidEmail(t *testing.T) {
	h := start(t)
	err := h.Svc.ResendCode(context.Background(), servicesaccount.ResendInput{Email: "bad-email"})
	requireValidation(t, err, "email", "email")
}

func TestResendCode_InvalidatesOldCodes(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	bootstrap(t, h, "root@example.com")
	registerT(t, h, "u@example.com", "pw-12345678", "1.2.3.4")

	h.Clock.Advance(time.Minute + time.Second)
	require.NoError(t, h.Svc.ResendCode(ctx, servicesaccount.ResendInput{Email: "u@example.com"}))

	// 重发之后，旧的未消费验证码都被作废。
	var count int64
	require.NoError(t, h.DB.Model(&model.EmailCode{}).
		Where("user_id = ? AND consumed_at IS NULL", userIDOf(t, h, "u@example.com")).
		Count(&count).Error)
	assert.Equal(t, int64(1), count, "只有最新一条验证码有效")
}
