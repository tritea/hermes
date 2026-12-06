package crypto_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/crypto"
)

// TestNewReadableCode 覆盖长度、字符集与随机性：8 位、只含无歧义字符、
// 不含 I/O/0/1，两次生成不同（32^8 的碰撞概率可忽略）。
func TestNewReadableCode(t *testing.T) {
	code, err := crypto.NewReadableCode(8)
	require.NoError(t, err)
	require.Len(t, code, 8)
	for _, r := range code {
		assert.True(t, strings.ContainsRune("ABCDEFGHJKLMNPQRSTUVWXYZ23456789", r),
			"字符 %q 不在无歧义字母表里", r)
	}
	for _, forbidden := range []string{"I", "O", "0", "1"} {
		assert.NotContains(t, code, forbidden)
	}

	other, err := crypto.NewReadableCode(8)
	require.NoError(t, err)
	assert.NotEqual(t, code, other, "两次随机生成不应相同")
}

func TestNewReadableCode_RejectsBadLength(t *testing.T) {
	for _, n := range []int{0, -1, 65} {
		_, err := crypto.NewReadableCode(n)
		require.Error(t, err, "长度 %d 应被拒绝", n)
	}
}
