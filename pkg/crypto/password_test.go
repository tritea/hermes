package crypto

import (
	"encoding/base64"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/argon2"
)

// base64RawStd 是测试里拼 PHC 串用的编码。
func base64RawStd(b []byte) string { return base64.RawStdEncoding.EncodeToString(b) }

// 生产参数的 PHC 头，与 system-design.md 第 4 节一致。
const wantHeader = "$argon2id$v=19$m=65536,t=1,p=4$"

func TestPasswordHasher_HashAndVerifyRoundTrip(t *testing.T) {
	h := NewDefaultHasher()
	encoded, err := h.Hash("pw-12345678")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(encoded, wantHeader), "编码串应为 PHC 形式 %s…，实际 %s", wantHeader, encoded)

	ok, err := h.Verify("pw-12345678", encoded)
	require.NoError(t, err)
	assert.True(t, ok, "正确口令应通过校验")

	ok, err = h.Verify("pw-wrong", encoded)
	require.NoError(t, err, "口令不匹配不是错误，返回 false")
	assert.False(t, ok)
}

func TestPasswordHasher_SaltIsRandomPerHash(t *testing.T) {
	h := NewDefaultHasher()
	a, err := h.Hash("same-password")
	require.NoError(t, err)
	b, err := h.Hash("same-password")
	require.NoError(t, err)
	assert.NotEqual(t, a, b, "同一口令两次散列应得到不同盐与不同编码串")
}

func TestPasswordHasher_VerifyHonorsRecordedParams(t *testing.T) {
	// 用非默认参数手工造一条旧记录：Verify 必须按记录里的参数重算，
	// 这样以后调参数不需要迁移旧口令。
	h := NewDefaultHasher()
	salt := []byte("0123456789abcdef")
	key := argon2.IDKey([]byte("legacy-pw"), salt, 2, 32*1024, 2, 32)
	legacy := "$argon2id$v=19$m=32768,t=2,p=2$" +
		base64RawStd(salt) + "$" + base64RawStd(key)

	ok, err := h.Verify("legacy-pw", legacy)
	require.NoError(t, err)
	assert.True(t, ok, "应按记录里的 m=32768,t=2,p=2 重算")

	ok, err = h.Verify("wrong", legacy)
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestPasswordHasher_VerifyMalformedRecords(t *testing.T) {
	h := NewDefaultHasher()
	cases := []struct {
		name    string
		encoded string
	}{
		{"empty", ""},
		{"not_phc", "plain-text"},
		{"wrong_algorithm", "$argon2i$v=19$m=65536,t=1,p=4$abc$def"},
		{"wrong_version", "$argon2id$v=16$m=65536,t=1,p=4$abc$def"},
		{"missing_params", "$argon2id$v=19$m=65536,t=1$abc$def"},
		{"bad_base64", "$argon2id$v=19$m=65536,t=1,p=4$!!!$!!!"},
		{"zero_memory", "$argon2id$v=19$m=0,t=1,p=4$abc$def"},
		{"zero_time", "$argon2id$v=19$m=65536,t=0,p=4$abc$def"},
		{"zero_threads", "$argon2id$v=19$m=65536,t=1,p=0$abc$def"},
		{"absurd_memory", "$argon2id$v=19$m=1048576,t=1,p=4$abc$def"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.Verify("pw", tc.encoded)
			require.Error(t, err, "损坏的记录应返回错误而不是 false")
		})
	}
}

func TestNewPasswordHasher_DefaultLimitIsFour(t *testing.T) {
	assert.Equal(t, 4, cap(NewDefaultHasher().sem), "生产散列器应同时最多 4 个（64 MiB × 4）")
	assert.Equal(t, 3, cap(NewPasswordHasher(3).sem))
	assert.Equal(t, 1, cap(NewPasswordHasher(0).sem), "非法上限应收敛为 1，不允许零容量")
}

// 更多调用方并发散列时，同时在算的不得超过名额数。
func TestPasswordHasher_SerializesCallsToSlotLimit(t *testing.T) {
	const limit, callers = 2, 8
	h := NewPasswordHasher(limit)

	var mu sync.Mutex
	running, peak := 0, 0
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.withSlot(func() {
				mu.Lock()
				running++
				if running > peak {
					peak = running
				}
				mu.Unlock()
				time.Sleep(10 * time.Millisecond) // 留出重叠窗口
				mu.Lock()
				running--
				mu.Unlock()
			})
		}()
	}
	wg.Wait()
	assert.LessOrEqual(t, peak, limit, "同时计算的调用数不得超过名额数")
}
