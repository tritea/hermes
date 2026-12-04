package crypto

import (
	"crypto/rand"
	"fmt"
	"math/big"
)

// NewNumericCode 生成 digits 位的数字验证码，等概率取自 [0, 10^digits)。
// 用 crypto/rand 拒绝采样，不留模偏置；前导零保留（6 位一律 6 个字符）。
func NewNumericCode(digits int) (string, error) {
	if digits < 1 || digits > 18 {
		return "", fmt.Errorf("验证码位数必须在 1 到 18 之间，收到 %d", digits)
	}
	limit := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits)), nil)
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return "", fmt.Errorf("failed to generate numeric code: %w", err)
	}
	return fmt.Sprintf("%0*d", digits, n.Int64()), nil
}
