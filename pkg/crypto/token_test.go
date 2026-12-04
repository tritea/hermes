package crypto_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/crypto"
)

func TestNewToken_HasEntropyAndHashesConsistently(t *testing.T) {
	plain, hashHex, err := crypto.NewToken(32)
	require.NoError(t, err)
	assert.Len(t, plain, 43, "32 字节 base64url 无填充是 43 个字符")
	assert.Len(t, hashHex, 64, "SHA-256 十六进制是 64 个字符")
	assert.Equal(t, hashHex, crypto.HashToken(plain), "散列与 NewToken 返回的一致")
}

func TestNewToken_UniqueAndUrlSafe(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 20; i++ {
		plain, _, err := crypto.NewToken(32)
		require.NoError(t, err)
		require.False(t, seen[plain], "令牌不得重复")
		seen[plain] = true
		assert.NotContains(t, plain, "+")
		assert.NotContains(t, plain, "/")
		assert.NotContains(t, plain, "=")
	}
}

func TestNewToken_RejectsNonPositiveEntropy(t *testing.T) {
	_, _, err := crypto.NewToken(0)
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "熵"))
}
