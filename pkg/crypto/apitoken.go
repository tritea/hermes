package crypto

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// ErrTokenFormat 表示凭证不是合法的 API Token 明文形态：
// 前缀、段数或每段的长度/字符集不对。
var ErrTokenFormat = errors.New("api token format invalid")

// API Token 明文的固定形态（tech-patterns 4.10、system-design 1.1）。
const (
	// APITokenPrefix 是明文前缀：鉴权按前缀区分两种凭证（api.md 第 3 节）。
	APITokenPrefix = "hermes_"
	// APITokenPublicIDChars 是 public_id 段的字符数（9 字节 base64url 无填充）。
	APITokenPublicIDChars = 12
	// APITokenSecretChars 是 secret 段的字符数（30 字节，240 位熵）。
	APITokenSecretChars = 40
)

// NewAPIToken 生成一个 API Token：plain 是完整明文
// hermes_<public_id>_<secret>，publicID 是明文中间那一段，secretHash 是
// secret 的 SHA-256 原始 32 字节（api_tokens.secret_hash 列）。
// 明文只在创建回应里出现一次，服务端不保存（api.md 第 6 节）。
func NewAPIToken() (plain, publicID string, secretHash []byte, err error) {
	// public_id 用 9 字节（12 个 base64url 字符），
	// secret 用 30 字节（40 个字符，240 位随机性，system-design 第 4 节）。
	pub := make([]byte, 9)
	sec := make([]byte, 30)
	if _, err := rand.Read(pub); err != nil {
		return "", "", nil, fmt.Errorf("failed to generate public id: %w", err)
	}
	if _, err := rand.Read(sec); err != nil {
		return "", "", nil, fmt.Errorf("failed to generate secret: %w", err)
	}
	publicID = base64.RawURLEncoding.EncodeToString(pub)
	secret := base64.RawURLEncoding.EncodeToString(sec)
	plain = APITokenPrefix + publicID + "_" + secret
	return plain, publicID, HashAPITokenSecret(secret), nil
}

// apiTokenPlainLen 是明文总长：前缀 + public_id + 分隔符 + secret。
const apiTokenPlainLen = len(APITokenPrefix) + APITokenPublicIDChars + 1 + APITokenSecretChars

// SplitAPIToken 拆解 API Token 明文。两段都是 base64url，段内本身可以
// 出现下划线，所以不能按分隔符切分：形态是定宽的，按位置取段并校验
// 前缀、分隔位与每段的长度/字符集，不查库。格式不对返回 ErrTokenFormat；
// hook 鉴权入口用它把格式不对的凭证统一按 401 处理，不区分细节
// （api.md 第 3 节）。
func SplitAPIToken(plain string) (publicID, secret string, err error) {
	sep := len(APITokenPrefix) + APITokenPublicIDChars
	if len(plain) != apiTokenPlainLen || !strings.HasPrefix(plain, APITokenPrefix) || plain[sep] != '_' {
		return "", "", fmt.Errorf("明文不是 %s<public_id>_<secret> 的定宽形态: %w", APITokenPrefix, ErrTokenFormat)
	}
	publicID = plain[len(APITokenPrefix):sep]
	secret = plain[sep+1:]
	for _, seg := range [2]string{publicID, secret} {
		if bad := badBase64URL(seg); bad {
			return "", "", fmt.Errorf("段字符集不是 base64url: %w", ErrTokenFormat)
		}
	}
	return publicID, secret, nil
}

// badBase64URL 报告一段字符是否不是合法的 base64url（无填充）：
// 解码失败或长度对不上都算不合法。
func badBase64URL(seg string) bool {
	decoded, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		return true
	}
	switch len(seg) {
	case APITokenPublicIDChars:
		return len(decoded) != 9
	case APITokenSecretChars:
		return len(decoded) != 30
	default:
		return true
	}
}

// VerifyAPITokenSecret 常量时间比较 secret 的 SHA-256 散列。
func VerifyAPITokenSecret(secret string, secretHash []byte) bool {
	if len(secretHash) != sha256.Size {
		return false
	}
	sum := sha256.Sum256([]byte(secret))
	return subtle.ConstantTimeCompare(sum[:], secretHash) == 1
}

// HashAPITokenSecret 计算 secret 的 SHA-256 原始 32 字节。
func HashAPITokenSecret(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}
