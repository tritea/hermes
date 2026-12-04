package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/mail"
)

func TestLogin_NewDeviceEmailFiresOncePerDevice(t *testing.T) {
	h := start(t)
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)

	// 第一次登录：没有同浏览器标识的登录记录，发新设备提醒。
	mustLoginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "Mozilla/5.0 desktop")
	sent := h.Mail.Sent()
	require.Len(t, sent, 1, "新设备登录应发一封提醒邮件")
	assert.Equal(t, mail.SubjectNewDeviceLogin, sent[0].Subject)
	assert.Equal(t, "u@example.com", sent[0].To)
	assert.Contains(t, sent[0].Body, "1.2.3.4")
	assert.Contains(t, sent[0].Body, "Mozilla/5.0 desktop")

	// 同设备反复登录：不再发。
	mustLoginAs(t, h, "u@example.com", "pw-12345678", "2.2.2.2", "Mozilla/5.0 desktop")
	mustLoginAs(t, h, "u@example.com", "pw-12345678", "3.3.3.3", "Mozilla/5.0 desktop")
	assert.Len(t, h.Mail.Sent(), 1, "同设备重复登录不发提醒")

	// 换浏览器标识：视为另一台设备，再发一封。
	mustLoginAs(t, h, "u@example.com", "pw-12345678", "4.4.4.4", "Mozilla/5.0 phone")
	assert.Len(t, h.Mail.Sent(), 2)

	// 推进 31 天：同一浏览器标识的记录都出了 30 天窗口，再发。
	h.Clock.Advance(31 * 24 * time.Hour)
	refreshed := mustLoginAs(t, h, "u@example.com", "pw-12345678", "5.5.5.5", "Mozilla/5.0 desktop")
	assert.Len(t, h.Mail.Sent(), 3)

	// 续期不是登录：last_seen_at 推进但不新增登录，不发新设备提醒。
	_, err := h.Svc.Refresh(context.Background(), refreshed.RefreshToken)
	require.NoError(t, err)
	assert.Len(t, h.Mail.Sent(), 3, "续期不是登录，不发新设备提醒")
}
