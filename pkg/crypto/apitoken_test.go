package crypto

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// apiTokenPattern 是明文形态 hermes_<public_id 12 字符>_<secret 40 字符>，
// base64url 无填充（tech-patterns 4.10、system-design 1.1）。
var apiTokenPattern = regexp.MustCompile(`^hermes_[A-Za-z0-9_-]{12}_[A-Za-z0-9_-]{40}$`)

func TestNewAPIToken_Format(t *testing.T) {
	plain, publicID, secretHash, err := NewAPIToken()
	require.NoError(t, err)
	assert.Regexp(t, apiTokenPattern, plain, "明文必须是固定形态")
	assert.Len(t, publicID, 12)
	assert.Len(t, secretHash, 32, "secret_hash 是 SHA-256 的原始 32 字节")
}

func TestNewAPIToken_Unique(t *testing.T) {
	seen := make(map[string]bool, 32)
	for i := 0; i < 32; i++ {
		plain, publicID, _, err := NewAPIToken()
		require.NoError(t, err)
		require.False(t, seen[plain], "明文不得重复")
		seen[plain] = true
		// 三段互相对应：publicID 就是前缀后的固定 12 个字符。
		const at = len("hermes_")
		assert.Equal(t, plain[at:at+12], publicID)
	}
}

func TestSplitAPIToken_RoundTrip(t *testing.T) {
	// 找一个 public_id 与 secret 都带下划线的明文：分隔符切分对它会切错，
	// 定宽解析必须不受影响（回归：base64url 字母表含 '_'）。
	var plain, publicID string
	for i := 0; i < 1000; i++ {
		p, pub, _, err := NewAPIToken()
		require.NoError(t, err)
		if strings.Contains(p[len("hermes_"):len("hermes_")+12], "_") &&
			strings.Contains(p[len(p)-40:], "_") {
			plain, publicID = p, pub
			break
		}
	}
	require.NotEmpty(t, plain, "1000 次内必然出现带下划线的段")

	gotPublicID, gotSecret, err := SplitAPIToken(plain)
	require.NoError(t, err)
	assert.Equal(t, publicID, gotPublicID)
	assert.Equal(t, plain[len("hermes_")+13:], gotSecret, "secret 是分隔位之后的全部 40 个字符")
}

func TestVerifyAPITokenSecret(t *testing.T) {
	plain, _, secretHash, err := NewAPIToken()
	require.NoError(t, err)
	secret := plain[len(plain)-40:]
	assert.True(t, VerifyAPITokenSecret(secret, secretHash))
	mutated := []byte(secret)
	mutated[0] ^= 0x01
	assert.False(t, VerifyAPITokenSecret(string(mutated), secretHash), "错 secret 不得通过")
	assert.False(t, VerifyAPITokenSecret(secret, nil), "空散列不得通过")
	assert.False(t, VerifyAPITokenSecret(secret, secretHash[:16]), "长度不对的散列不得通过")
}

func TestSplitAPIToken_RejectsMalformed(t *testing.T) {
	plain, _, _, err := NewAPIToken()
	require.NoError(t, err)

	cases := map[string]string{
		"空串":         "",
		"没有前缀":       strings.TrimPrefix(plain, "hermes_"),
		"只有前缀":       "hermes_",
		"缺 secret":   plain[:len("hermes_")+12],
		"public太短":   plain[:len("hermes_")+11] + "_" + plain[len(plain)-40:],
		"secret太短":   plain[:len(plain)-10],
		"secret太长":   plain + "aaaa",
		"非base64url": "hermes_" + plain[len("hermes_"):len("hermes_")+12] + "_" + strings.Repeat("?", 40),
	}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := SplitAPIToken(bad)
			require.ErrorIs(t, err, ErrTokenFormat)
		})
	}
}
