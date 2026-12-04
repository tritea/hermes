package crypto_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/crypto"
)

func TestNewNumericCode_HasRightShape(t *testing.T) {
	for i := 0; i < 50; i++ {
		code, err := crypto.NewNumericCode(6)
		require.NoError(t, err)
		assert.Len(t, code, 6, "6 位验证码必须 6 个字符，前导零保留")
		for _, r := range code {
			assert.True(t, r >= '0' && r <= '9')
		}
	}
}

func TestNewNumericCode_RejectsBadLength(t *testing.T) {
	_, err := crypto.NewNumericCode(0)
	require.Error(t, err)
	_, err = crypto.NewNumericCode(19)
	require.Error(t, err)
}
