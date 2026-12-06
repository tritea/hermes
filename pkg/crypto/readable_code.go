package crypto

import (
	"crypto/rand"
	"fmt"
	"math/big"
)

// readableAlphabet 是人工转录友好的字符集：去掉容易混淆的 I、O、0、1。
// 首次初始化码用它生成，用户从启动日志抄到网页时不容易认错。
const readableAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// NewReadableCode 生成 length 位、取值于 readableAlphabet 的随机码。
// 用 crypto/rand 拒绝采样，等概率且无模偏置。
func NewReadableCode(length int) (string, error) {
	if length < 1 || length > 64 {
		return "", fmt.Errorf("初始化码长度必须在 1 到 64 之间，收到 %d", length)
	}
	limit := big.NewInt(int64(len(readableAlphabet)))
	out := make([]byte, length)
	for i := range out {
		n, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", fmt.Errorf("failed to generate readable code: %w", err)
		}
		out[i] = readableAlphabet[n.Int64()]
	}
	return string(out), nil
}
