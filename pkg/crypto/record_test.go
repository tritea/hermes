package crypto_test

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/crypto"
)

// 主密钥表：两个 32 字节测试密钥，k2 为激活编号。只为测试生成，禁止用于生产。
var (
	masterK1 = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	masterK2 = base64.StdEncoding.EncodeToString([]byte("fedcba9876543210fedcba9876543210"))
)

func newTestKeyring(t *testing.T, active string) *crypto.Keyring {
	t.Helper()
	k, err := crypto.NewKeyring(map[string]string{"k1": masterK1, "k2": masterK2}, active)
	require.NoError(t, err)
	return k
}

func TestKeyring_SealOpenRoundTrip(t *testing.T) {
	k := newTestKeyring(t, "k2")
	plaintext := []byte("机密字段内容 secret-value")

	blob, err := k.Seal("user_fields", "recovery_code", "018f3e2a-1", "owner-1", plaintext)
	require.NoError(t, err)

	got, err := k.Open("user_fields", "recovery_code", "018f3e2a-1", "owner-1", blob)
	require.NoError(t, err)
	assert.Equal(t, plaintext, got)
}

func TestKeyring_SameInputSealsDifferently(t *testing.T) {
	k := newTestKeyring(t, "k1")
	a, err := k.Seal("t", "f", "r", "o", []byte("same"))
	require.NoError(t, err)
	b, err := k.Seal("t", "f", "r", "o", []byte("same"))
	require.NoError(t, err)
	assert.NotEqual(t, a, b, "盐与随机数每次都是新的，密文不应相同")
}

func TestKeyring_LayoutIsVersionKeyIDSaltNonceCiphertext(t *testing.T) {
	k := newTestKeyring(t, "k2")
	blob, err := k.Seal("t", "f", "r", "o", []byte("x"))
	require.NoError(t, err)

	require.GreaterOrEqual(t, len(blob), 2)
	assert.Equal(t, byte(1), blob[0], "版本字节固定为 1")
	idLen := int(blob[1])
	assert.Equal(t, 2, idLen, "keyID 长度字节应与编号字节数一致")
	assert.Equal(t, "k2", string(blob[2:2+idLen]), "加密必须用 active 编号")
	// 布局总长：2 + keyID + 32 盐 + 12 nonce + 1 明文 + 16 tag
	assert.Equal(t, 2+idLen+32+12+1+16, len(blob))
}

func TestKeyring_AADTamperInAnyComponentFails(t *testing.T) {
	k := newTestKeyring(t, "k1")
	blob, err := k.Seal("user_fields", "recovery_code", "018f3e2a-1", "owner-1", []byte("x"))
	require.NoError(t, err)

	// 表名、字段名、记录 ID、属主 ID 任一不匹配都解不开：密文挪不到别的记录上。
	cases := []struct {
		name                    string
		table, field, id, owner string
	}{
		{"wrong_table", "other_table", "recovery_code", "018f3e2a-1", "owner-1"},
		{"wrong_field", "user_fields", "other_field", "018f3e2a-1", "owner-1"},
		{"wrong_record_id", "user_fields", "recovery_code", "other-id", "owner-1"},
		{"wrong_owner", "user_fields", "recovery_code", "018f3e2a-1", "owner-2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := k.Open(tc.table, tc.field, tc.id, tc.owner, blob)
			require.Error(t, err, "AAD 任一分量被改都必须解密失败")
		})
	}
}

func TestKeyring_CrossRecordCiphertextSwapFails(t *testing.T) {
	k := newTestKeyring(t, "k1")
	blobA, err := k.Seal("user_fields", "recovery_code", "record-a", "owner-1", []byte("a 的秘密"))
	require.NoError(t, err)
	blobB, err := k.Seal("user_fields", "recovery_code", "record-b", "owner-1", []byte("b 的秘密"))
	require.NoError(t, err)

	// 同字段不同记录对调密文：双方都必须失败。
	_, err = k.Open("user_fields", "recovery_code", "record-a", "owner-1", blobB)
	require.Error(t, err)
	_, err = k.Open("user_fields", "recovery_code", "record-b", "owner-1", blobA)
	require.Error(t, err)

	// 不同字段之间对调同样失败。
	blobField, err := k.Seal("user_fields", "other_field", "record-a", "owner-1", []byte("x"))
	require.NoError(t, err)
	_, err = k.Open("user_fields", "recovery_code", "record-a", "owner-1", blobField)
	require.Error(t, err)
}

func TestKeyring_TamperedBlobFails(t *testing.T) {
	k := newTestKeyring(t, "k1")
	blob, err := k.Seal("t", "f", "r", "o", []byte("payload"))
	require.NoError(t, err)

	t.Run("ciphertext_bit_flip", func(t *testing.T) {
		tampered := bytes.Clone(blob)
		tampered[len(tampered)-1] ^= 0xFF
		_, err := k.Open("t", "f", "r", "o", tampered)
		require.Error(t, err)
	})
	t.Run("version_byte", func(t *testing.T) {
		tampered := bytes.Clone(blob)
		tampered[0] = 2
		_, err := k.Open("t", "f", "r", "o", tampered)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "版本")
	})
	t.Run("key_id_byte", func(t *testing.T) {
		tampered := bytes.Clone(blob)
		tampered[2] = 'X' // k1 → X1
		_, err := k.Open("t", "f", "r", "o", tampered)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "不在密钥表里")
	})
	t.Run("truncated", func(t *testing.T) {
		_, err := k.Open("t", "f", "r", "o", blob[:len(blob)-8])
		require.Error(t, err)
	})
	t.Run("too_short", func(t *testing.T) {
		_, err := k.Open("t", "f", "r", "o", []byte{1})
		require.Error(t, err)
	})
}

func TestKeyring_MultiKeyRotation(t *testing.T) {
	k := newTestKeyring(t, "k1")

	// 旧数据用 k1 加密。
	old, err := k.Seal("t", "f", "r", "o", []byte("旧数据"))
	require.NoError(t, err)
	assert.Equal(t, "k1", string(old[2:4]))

	// 轮换：新增 k2 并激活。旧记录仍按 k1 解开。
	rotated := newTestKeyring(t, "k2")
	got, err := rotated.Open("t", "f", "r", "o", old)
	require.NoError(t, err, "换 active 编号后旧记录必须仍能按原 keyID 解密")
	assert.Equal(t, []byte("旧数据"), got)

	// 新加密一律用 k2。
	fresh, err := rotated.Seal("t", "f", "r", "o", []byte("新数据"))
	require.NoError(t, err)
	assert.Equal(t, "k2", string(fresh[2:4]), "加密必须用当前激活的编号")
}

func TestKeyring_LargePlaintextRoundTrip(t *testing.T) {
	k := newTestKeyring(t, "k1")
	plaintext := []byte(strings.Repeat("长文本字段 ", 400)) // 远超一块的大小
	blob, err := k.Seal("t", "f", "r", "o", plaintext)
	require.NoError(t, err)
	got, err := k.Open("t", "f", "r", "o", blob)
	require.NoError(t, err)
	assert.Equal(t, plaintext, got)
}

func TestNewKeyring_RejectsBadMasterKeys(t *testing.T) {
	cases := []struct {
		name   string
		keys   map[string]string
		active string
	}{
		{"empty_table", map[string]string{}, "k1"},
		{"nil_table", nil, "k1"},
		{"active_missing", map[string]string{"k1": masterK1}, "k2"},
		{"active_empty", map[string]string{"k1": masterK1}, ""},
		{"bad_base64", map[string]string{"k1": "!!!"}, "k1"},
		{"wrong_size", map[string]string{"k1": base64.StdEncoding.EncodeToString([]byte("short"))}, "k1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := crypto.NewKeyring(tc.keys, tc.active)
			require.Error(t, err)
		})
	}
}

// TestRecordKeyID 从密文里读编号：轮换命令按它跳过已在激活编号上的行。
func TestRecordKeyID(t *testing.T) {
	k := newTestKeyring(t, "k2")
	blob, err := k.Seal("t", "f", "r", "o", []byte("x"))
	require.NoError(t, err)

	id, err := crypto.RecordKeyID(blob)
	require.NoError(t, err)
	assert.Equal(t, "k2", id)
	assert.Equal(t, "k2", k.ActiveID())

	_, err = crypto.RecordKeyID([]byte{1})
	require.Error(t, err, "太短的密文读不出编号")
	_, err = crypto.RecordKeyID([]byte{9, 0})
	require.Error(t, err, "版本不对读不出编号")
}
