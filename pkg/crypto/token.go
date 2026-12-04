package crypto

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

// NewToken 生成一次性令牌：plain 是 base64url 的随机串（n 字节熵），
// hashHex 是它的 SHA-256 小写十六进制。令牌只存散列（system-design 1.1），
// 用于 refresh token 与找回密码的重置令牌。
func NewToken(n int) (plain string, hashHex string, err error) {
	if n < 1 {
		return "", "", fmt.Errorf("令牌的熵字节数必须为正，收到 %d", n)
	}
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return "", "", fmt.Errorf("failed to generate token: %w", err)
	}
	plain = base64.RawURLEncoding.EncodeToString(raw)
	return plain, HashToken(plain), nil
}

// HashToken 计算令牌的 SHA-256 小写十六进制散列。库里的 token_hash /
// refresh_hash 列都是这个形式。
func HashToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}
