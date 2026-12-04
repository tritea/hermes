package codec_test

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/repository/codec"
)

// 测试主密钥表：只为测试生成，禁止用于生产。
var (
	masterK1 = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	masterK2 = base64.StdEncoding.EncodeToString([]byte("fedcba9876543210fedcba9876543210"))
)

func newCodec(t *testing.T, active string) *codec.Codec {
	t.Helper()
	keys, err := crypto.NewKeyring(map[string]string{"k1": masterK1, "k2": masterK2}, active)
	require.NoError(t, err)
	return codec.New(keys)
}

// TestCodec_RoundTripPerColumn 每个加密列各自成对往返；密文带布局头。
func TestCodec_RoundTripPerColumn(t *testing.T) {
	c := newCodec(t, "k2")
	owner, record := "user-1", "req-1"
	pt := []byte(`{"command":"rm -rf /tmp/x"}`)

	cases := []struct {
		name  string
		seal  func(string, string, []byte) ([]byte, error)
		open  func(string, string, []byte) ([]byte, error)
		field string
	}{
		{"requests.content", c.SealRequestsContent, c.OpenRequestsContent, "content"},
		{"requests.decision_message", c.SealRequestDecisionMessage, c.OpenRequestDecisionMessage, "decision_message"},
		{"requests.answers", c.SealRequestAnswers, c.OpenRequestAnswers, "answers"},
		{"instructions.body", c.SealInstructionsBody, c.OpenInstructionsBody, "body"},
		{"notices.body", c.SealNoticesBody, c.OpenNoticesBody, "body"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			blob, err := tc.seal(owner, record, pt)
			require.NoError(t, err)
			assert.NotContains(t, string(blob), "rm -rf", "密文不能含明文片段")

			require.GreaterOrEqual(t, len(blob), 2)
			assert.Equal(t, byte(1), blob[0], "版本字节为 1")
			idLen := int(blob[1])
			assert.Equal(t, "k2", string(blob[2:2+idLen]), "加密必须用激活编号")

			got, err := tc.open(owner, record, blob)
			require.NoError(t, err)
			assert.Equal(t, pt, got)
			_ = tc.field
		})
	}
}

// TestCodec_AADComponentMismatchFails 换属主或换记录 ID 都解不开：
// 密文挪不到别的行上（票 15 验收第 1 条的仓储侧表现）。
func TestCodec_AADComponentMismatchFails(t *testing.T) {
	c := newCodec(t, "k1")
	blob, err := c.SealRequestsContent("user-1", "req-1", []byte("秘密"))
	require.NoError(t, err)

	cases := []struct {
		name  string
		owner string
		id    string
	}{
		{"wrong_owner", "user-2", "req-1"},
		{"wrong_record", "user-1", "req-2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := c.OpenRequestsContent(tc.owner, tc.id, blob)
			require.Error(t, err)
		})
	}
}

// TestCodec_EmptyPlaintextStaysNil 空明文与空密文都按“没有值”处理：
// 存 NULL、读回 nil，不产生 16 字节的空密文。
func TestCodec_EmptyPlaintextStaysNil(t *testing.T) {
	c := newCodec(t, "k1")
	blob, err := c.SealRequestsContent("u", "r", nil)
	require.NoError(t, err)
	assert.Nil(t, blob)
	blob, err = c.SealRequestsContent("u", "r", []byte{})
	require.NoError(t, err)
	assert.Nil(t, blob)

	got, err := c.OpenRequestsContent("u", "r", nil)
	require.NoError(t, err)
	assert.Nil(t, got)

	// 跨列复用同一约定：answers 空值同样返回 nil。
	blob, err = c.SealRequestAnswers("u", "r", nil)
	require.NoError(t, err)
	assert.Nil(t, blob)
}

// TestCodec_MultiKeyOldCiphertextStillReadable 旧编号密文可解、新写入用
// 激活编号（票 15 验收第 1 条）。
func TestCodec_MultiKeyOldCiphertextStillReadable(t *testing.T) {
	old := newCodec(t, "k1")
	blob, err := old.SealRequestsContent("u", "r", []byte("旧数据"))
	require.NoError(t, err)
	assert.Equal(t, "k1", mustKeyID(t, blob))

	rotated := newCodec(t, "k2")
	got, err := rotated.OpenRequestsContent("u", "r", blob)
	require.NoError(t, err, "换激活编号后旧记录必须仍能按原编号解密")
	assert.Equal(t, []byte("旧数据"), got)

	fresh, err := rotated.SealRequestsContent("u", "r", []byte("新数据"))
	require.NoError(t, err)
	assert.Equal(t, "k2", mustKeyID(t, fresh))
}

// mustKeyID 用 pkg/crypto 的导出助手取密文里的编号。
func mustKeyID(t *testing.T, blob []byte) string {
	t.Helper()
	id, err := crypto.RecordKeyID(blob)
	require.NoError(t, err)
	return id
}
