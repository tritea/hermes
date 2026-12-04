package token_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

func TestVerifyHookToken_OKAndStampsUsage(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "u@example.com", "user", model.UserStatusActive, nil)
	plain := h.seedToken(t, uid, "本机")

	got, err := h.Svc.VerifyHookToken(ctxIP(), plain)
	require.NoError(t, err)
	assert.Equal(t, uid, got.UserID)
	assert.Equal(t, model.APITokenPurposeHooks, got.Purpose)

	// 最近使用被盖上：时间取业务时钟，地址取 context（pkg/contextx）。
	var row model.APIToken
	require.NoError(t, h.DB.Where("user_id = ?", uid).First(&row).Error)
	require.NotNil(t, row.LastUsedAt)
	assert.True(t, row.LastUsedAt.Equal(h.Clock.Now()))
	assert.Equal(t, "1.2.3.4", row.LastUsedIP)
}

func TestVerifyHookToken_RejectsAllInvalid(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "u@example.com", "user", model.UserStatusActive, nil)
	plain := h.seedToken(t, uid, "本机")
	revoked := h.seedToken(t, uid, "已吊销", func(tok *model.APIToken) {
		at := h.Clock.Now()
		tok.RevokedAt = &at
	})
	expired := h.seedToken(t, uid, "已过期", func(tok *model.APIToken) {
		at := h.Clock.Now().Add(-time.Minute)
		tok.ExpiresAt = &at
	})
	foreignPurpose := h.seedToken(t, uid, "别的用途", func(tok *model.APIToken) {
		tok.Purpose = "future"
	})
	disabled := h.seedUser(t, "disabled@example.com", "user", model.UserStatusDisabled, nil)
	disabledPlain := h.seedToken(t, disabled, "停用用户的")

	cases := []struct {
		name  string
		plain string
	}{
		{"格式不对", "not-a-token"},
		{"没有前缀", plain[len("hermes_"):]},
		{"错secret", mutateSecret(plain)},
		{"完全未知", "hermes_AAAAAAAAAAAA_BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"},
		{"已吊销", revoked},
		{"已过期", expired},
		{"别的用途", foreignPurpose},
		{"用户已停用", disabledPlain},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.Svc.VerifyHookToken(ctxIP(), tc.plain)
			require.Error(t, err)
			assert.Equal(t, 401, statusOf(t, err))
			assert.Equal(t, model.CodeUnauthorized, codeOf(t, err))
		})
	}
}

// mutateSecret 翻转明文里 secret 段的第一个字符（保持长度与字符集）。
func mutateSecret(plain string) string {
	at := len("hermes_") + 12 + 1
	b := []byte(plain)
	if b[at] == 'A' {
		b[at] = 'B'
	} else {
		b[at] = 'A'
	}
	return string(b)
}
