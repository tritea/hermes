// vapid gen 用例：输出可直接粘贴进 config.yaml 的 webpush 段；密钥是
// 合法的 base64url 且长度符合 P-256（公钥 65 字节、私钥 32 字节）；
// 两次生成互不相同（每次部署用自己的密钥对）。
package cmd

import (
	"bytes"
	"encoding/base64"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runVapidGen 跑一次 vapid gen 并返回命令输出。
func runVapidGen(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	root := NewRootCmd()
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append([]string{"vapid", "gen"}, args...))
	require.NoError(t, root.Execute())
	return out.String()
}

// vapidValue 从输出里取某个键的引号值。
func vapidValue(t *testing.T, output, key string) string {
	t.Helper()
	re := regexp.MustCompile(`(?m)^\s*` + key + `: "([^"]+)"`)
	m := re.FindStringSubmatch(output)
	require.NotNil(t, m, "输出应包含 %s", key)
	return m[1]
}

func TestVapidGen_PrintsPasteableConfig(t *testing.T) {
	out := runVapidGen(t, "--subject", "mailto:ops@example.com")
	assert.Contains(t, out, "webpush:", "输出是 webpush 配置段")
	assert.Contains(t, out, `vapid_subject: "mailto:ops@example.com"`)

	pub := vapidValue(t, out, "vapid_public_key")
	priv := vapidValue(t, out, "vapid_private_key")
	pubRaw, err := base64.RawURLEncoding.DecodeString(pub)
	require.NoError(t, err, "公钥必须是 base64url")
	assert.Len(t, pubRaw, 65, "公钥是未压缩 P-256 点（65 字节）")
	privRaw, err := base64.RawURLEncoding.DecodeString(priv)
	require.NoError(t, err, "私钥必须是 base64url")
	assert.Len(t, privRaw, 32, "私钥是 32 字节")
}

func TestVapidGen_RunsAreIndependent(t *testing.T) {
	first := runVapidGen(t)
	second := runVapidGen(t)
	assert.NotEqual(t,
		vapidValue(t, first, "vapid_private_key"),
		vapidValue(t, second, "vapid_private_key"),
		"两次生成必须是不同的密钥对")
	assert.True(t, strings.Contains(first, "mailto:admin@example.com"),
		"缺省 subject 是 mailto 占位，部署时可改")
}
