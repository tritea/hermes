// 票 54 实时图片的契约用例（阶段 0）：占位 JSON 的严格解析与回写、帧常量
// 的边界（分块大小与读上限的关系、窗口缺省）。本文件里的常量与
// ImagePlaceholder 是两侧（服务器与远程助手）的单一事实源，代理侧用
// TestImagePlaceholderJSON_RoundTrip 对拍线上形态。
package agentserver_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/services/agentserver"
)

// 契约用例的固定值：合法 sid、记录行 uuid 与解码后字节的 sha256。
const (
	contractSID   = "sid-abc-123"
	contractLine  = "9b2f0c1e-5d4a-4b8c-8e7f-1a2b3c4d5e6f"
	contractSHA   = "91265dbf1a7f2299c1d2e3f4a5b6c7d8e9f0a1b2c3d4e5f6a7b8c9d0e1f2a3b4"
	contractValid = `{"v":1,"sid":"` + contractSID + `","line":"` + contractLine + `","n":0,` +
		`"w":390,"h":844,"bytes":23813,"type":"image/png","sha256":"` + contractSHA + `"}`
)

// TestParseImagePlaceholder 钉住占位的严格解析：字段、格式防线与拒绝矩阵。
func TestParseImagePlaceholder(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr bool
		want    agentserver.ImagePlaceholder
	}{
		{
			name: "合法占位",
			raw:  contractValid,
			want: agentserver.ImagePlaceholder{
				Version: 1, SID: contractSID, Line: contractLine, Index: 0,
				Width: 390, Height: 844, Bytes: 23813, MediaType: "image/png", SHA256: contractSHA,
			},
		},
		{
			name: "缺媒体类型回退 octet-stream",
			raw:  `{"v":1,"sid":"abc","line":"` + contractLine + `","n":2,"w":0,"h":0,"bytes":1,"sha256":"` + contractSHA + `"}`,
			want: agentserver.ImagePlaceholder{
				Version: 1, SID: "abc", Line: contractLine, Index: 2, Bytes: 1,
				MediaType: "application/octet-stream", SHA256: contractSHA,
			},
		},
		{
			name:    "整体超过 1024 字节",
			raw:     `{"v":1,"sid":"abc","line":"` + contractLine + `","n":0,"w":0,"h":0,"bytes":0,"sha256":"` + contractSHA + `","pad":"` + strings.Repeat("x", 1100) + `"}`,
			wantErr: true,
		},
		{
			name:    "版本不是 1",
			raw:     `{"v":2,"sid":"abc","line":"` + contractLine + `","n":0,"w":0,"h":0,"bytes":0,"sha256":"` + contractSHA + `"}`,
			wantErr: true,
		},
		{
			name:    "sid 含路径分隔符",
			raw:     `{"v":1,"sid":"a/b","line":"` + contractLine + `","n":0,"w":0,"h":0,"bytes":0,"sha256":"` + contractSHA + `"}`,
			wantErr: true,
		},
		{
			name:    "sid 含路径穿越",
			raw:     `{"v":1,"sid":"a..b","line":"` + contractLine + `","n":0,"w":0,"h":0,"bytes":0,"sha256":"` + contractSHA + `"}`,
			wantErr: true,
		},
		{
			name:    "sid 为空",
			raw:     `{"v":1,"sid":"","line":"` + contractLine + `","n":0,"w":0,"h":0,"bytes":0,"sha256":"` + contractSHA + `"}`,
			wantErr: true,
		},
		{
			name:    "line 不是 uuid",
			raw:     `{"v":1,"sid":"abc","line":"not-a-uuid","n":0,"w":0,"h":0,"bytes":0,"sha256":"` + contractSHA + `"}`,
			wantErr: true,
		},
		{
			name:    "sha256 不是 64 位 hex",
			raw:     `{"v":1,"sid":"abc","line":"` + contractLine + `","n":0,"w":0,"h":0,"bytes":0,"sha256":"xyz"}`,
			wantErr: true,
		},
		{
			name:    "块序号为负",
			raw:     `{"v":1,"sid":"abc","line":"` + contractLine + `","n":-1,"w":0,"h":0,"bytes":0,"sha256":"` + contractSHA + `"}`,
			wantErr: true,
		},
		{
			name:    "字节数为负",
			raw:     `{"v":1,"sid":"abc","line":"` + contractLine + `","n":0,"w":0,"h":0,"bytes":-5,"sha256":"` + contractSHA + `"}`,
			wantErr: true,
		},
		{
			name:    "多余字段拒绝（封闭 JSON，只增不改须升版本）",
			raw:     `{"v":1,"sid":"abc","line":"` + contractLine + `","n":0,"w":0,"h":0,"bytes":0,"sha256":"` + contractSHA + `","extra":1}`,
			wantErr: true,
		},
		{
			name:    "非法 JSON",
			raw:     `{"v":1,`,
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := agentserver.ParseImagePlaceholder(tt.raw)
			if tt.wantErr {
				require.Error(t, err, "应拒绝：%s", tt.raw)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			// 解析通过的必须能通过独立校验（两入口同一防线）。
			assert.NoError(t, got.Validate())
		})
	}
}

// TestImagePlaceholderJSON_RoundTrip 回写形态：键序固定（代理侧按线上形态
// 对拍）、长度计入防线、解析回原值。
func TestImagePlaceholderJSON_RoundTrip(t *testing.T) {
	in := agentserver.ImagePlaceholder{
		Version: 1, SID: contractSID, Line: contractLine, Index: 1,
		Width: 800, Height: 600, Bytes: 12345, MediaType: "image/jpeg", SHA256: contractSHA,
	}
	raw := in.JSON()
	require.Contains(t, raw, `"v":1`, "键序：v 在最前")
	require.True(t, strings.HasPrefix(raw, `{"v":1,"sid":"`), "键序必须与契约一致：%s", raw)
	require.True(t, strings.HasSuffix(raw, `"sha256":"`+contractSHA+`"}`), "键序：sha256 收尾：%s", raw)
	assert.LessOrEqual(t, len(raw), agentserver.ImagePlaceholderMaxBytes, "合法占位必须落在防线内")

	out, err := agentserver.ParseImagePlaceholder(raw)
	require.NoError(t, err)
	assert.Equal(t, in, out)
}

// TestImageChunkRawBytes_FitsReadLimit 把“块内独立补齐后低于服务端读上限”
// 钉成测试：1.5 MiB 是 3 的倍数，标准 base64 后恰 2 MiB，低于 4 MiB 读限。
func TestImageChunkRawBytes_FitsReadLimit(t *testing.T) {
	assert.Equal(t, 0, agentserver.ImageChunkRawBytes%3, "块大小必须是 3 的倍数（块内独立补齐）")
	assert.Less(t, agentserver.ImageChunkRawBytes/3*4, int(agentserver.AgentReadLimit),
		"单帧编码后必须低于服务端 4 MiB 读上限")
	assert.Equal(t, 2, agentserver.ImageFetchWindow, "在途块窗口缺省 2")
	assert.Equal(t, 25<<20, agentserver.ImageOriginalMaxBytes, "原图上限 25 MiB")
	assert.Equal(t, 1600, agentserver.ImagePreviewMaxEdge)
}

// TestIsValidImageVariant 变体词汇：preview/original，缺省 preview。
func TestIsValidImageVariant(t *testing.T) {
	assert.True(t, agentserver.IsValidImageVariant(agentserver.ImageVariantPreview))
	assert.True(t, agentserver.IsValidImageVariant(agentserver.ImageVariantOriginal))
	for _, v := range []string{"", "full", "thumb", "PREVIEW"} {
		assert.False(t, agentserver.IsValidImageVariant(v), "%q 不在词汇内", v)
	}
}
