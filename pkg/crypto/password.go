package crypto

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// argon2id 参数，与 system-design.md 第 4 节一致：
// 内存 64 MiB、迭代 1 次、并行 4 路、输出 32 字节、盐 16 字节。
const (
	argonTime      = 1
	argonMemoryKiB = 64 * 1024
	argonThreads   = 4
	argonKeyLen    = 32
	argonSaltLen   = 16
	argonVersion   = 19 // argon2.Version
	// DefaultHashLimit 是同时计算的口令散列上限：64 MiB × 4 ≈ 256 MiB 内存峰值。
	DefaultHashLimit = 4
)

// 防御上限：Verify 按记录里的参数重算，损坏或被篡改的记录
// 不得把内存或 CPU 拖到离谱的值。
const (
	maxArgonMemoryKiB = 4 * 64 * 1024
	maxArgonTime      = 16
	maxArgonThreads   = 64
)

// PasswordHasher 是 argon2id 口令散列器，内部信号量限制并发。
// 零值不可用，用 NewPasswordHasher 或 NewDefaultHasher 构造。
type PasswordHasher struct {
	sem chan struct{}
}

// NewPasswordHasher 返回同时最多 limit 个散列计算的散列器。
func NewPasswordHasher(limit int) *PasswordHasher {
	if limit < 1 {
		limit = 1
	}
	return &PasswordHasher{sem: make(chan struct{}, limit)}
}

// NewDefaultHasher 返回生产用的散列器：同时最多 4 个。
func NewDefaultHasher() *PasswordHasher { return NewPasswordHasher(DefaultHashLimit) }

// Hash 用随机盐计算 argon2id，返回 PHC 形式的编码串。
// 参数与盐都在编码串里，Verify 按它重算：以后调参数不需要迁移旧口令。
func (h *PasswordHasher) Hash(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("failed to generate salt: %w", err)
	}
	var key []byte
	h.withSlot(func() {
		key = argon2.IDKey([]byte(password), salt, argonTime, argonMemoryKiB, argonThreads, argonKeyLen)
	})
	return encodeArgon(argonParams{time: argonTime, memoryKiB: argonMemoryKiB, threads: argonThreads}, salt, key), nil
}

// Verify 重算并常量时间比较。编码串解析失败返回错误（记录损坏），
// 口令不匹配返回 (false, nil)。
func (h *PasswordHasher) Verify(password, encoded string) (bool, error) {
	params, salt, want, err := decodeArgon(encoded)
	if err != nil {
		return false, err
	}
	var got []byte
	h.withSlot(func() {
		got = argon2.IDKey([]byte(password), salt, params.time, params.memoryKiB, params.threads, uint32(len(want)))
	})
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// withSlot 占用一个并发名额执行 fn：同时最多 limit 个 fn 在跑，
// 其余在 channel 上排队。信号量只圈住 CPU 密集的散列本身。
func (h *PasswordHasher) withSlot(fn func()) {
	h.sem <- struct{}{}
	defer func() { <-h.sem }()
	fn()
}

// argonParams 是编码串里记录的散列参数。
type argonParams struct {
	time      uint32
	memoryKiB uint32
	threads   uint8
}

// encodeArgon 拼成 PHC 格式：$argon2id$v=19$m=…,t=…,p=…$盐$密钥。
func encodeArgon(p argonParams, salt, key []byte) string {
	b64 := base64.RawStdEncoding.EncodeToString
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argonVersion, p.memoryKiB, p.time, p.threads, b64(salt), b64(key))
}

// decodeArgon 解析 PHC 编码串，取出参数、盐与期望密钥。
func decodeArgon(encoded string) (argonParams, []byte, []byte, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" {
		return argonParams{}, nil, nil, fmt.Errorf("口令记录不是合法的 PHC 编码串")
	}
	if parts[1] != "argon2id" {
		return argonParams{}, nil, nil, fmt.Errorf("口令记录的算法 %q 不是 argon2id", parts[1])
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argonVersion {
		return argonParams{}, nil, nil, fmt.Errorf("口令记录的版本 %q 不是 v=%d", parts[2], argonVersion)
	}
	var p argonParams
	var threads int
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.memoryKiB, &p.time, &threads); err != nil {
		return argonParams{}, nil, nil, fmt.Errorf("口令记录的参数段 %q 无法解析：m=…,t=…,p=…", parts[3])
	}
	if err := checkParams(p.memoryKiB, p.time, threads); err != nil {
		return argonParams{}, nil, nil, err
	}
	p.threads = uint8(threads)
	b64 := base64.RawStdEncoding.DecodeString
	salt, err := b64(parts[4])
	if err != nil {
		return argonParams{}, nil, nil, fmt.Errorf("口令记录的盐不是合法 base64: %w", err)
	}
	want, err := b64(parts[5])
	if err != nil {
		return argonParams{}, nil, nil, fmt.Errorf("口令记录的密钥不是合法 base64: %w", err)
	}
	if len(salt) == 0 || len(want) < argonKeyLen {
		return argonParams{}, nil, nil, fmt.Errorf("口令记录的盐或密钥长度不足")
	}
	return p, salt, want, nil
}

// checkParams 拒绝零值与超出防御上限的参数。
func checkParams(memoryKiB, time uint32, threads int) error {
	if memoryKiB == 0 || time == 0 || threads == 0 {
		return fmt.Errorf("口令记录的参数必须为正：m=%d,t=%d,p=%d", memoryKiB, time, threads)
	}
	if memoryKiB > maxArgonMemoryKiB || time > maxArgonTime || threads > maxArgonThreads {
		return fmt.Errorf("口令记录的参数超出防御上限：m=%d,t=%d,p=%d", memoryKiB, time, threads)
	}
	return nil
}
