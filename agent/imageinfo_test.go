// 图片块元数据的用例（票 54）：content 里图片块的文档序枚举（顶层与
// tool_result 嵌套同序计数）、宽高/字节/sha256 的流式计算、记录文件键校验、
// 占位 JSON 形态。图片一律测试内用标准库编码器生成，不碰真实截图。
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pngBytes 生成 w×h 的纯色 PNG。
func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

// jpegBytes 生成 w×h 的纯色 JPEG。
func jpegBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}))
	return buf.Bytes()
}

// imageSourceJSON 把解码后的图片字节折成 tool_result 里 image 块的 base64
// source 形态（plan §1(a) 实测）。
func imageSourceJSON(t *testing.T, data []byte, mediaType string) string {
	t.Helper()
	return `{"type":"image","source":{"type":"base64","media_type":"` + mediaType +
		`","data":"` + base64.StdEncoding.EncodeToString(data) + `"}}`
}

// sha256HexOf 取解码后字节的 sha256（测试期望值的来源）。
func sha256HexOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// TestContentImages 枚举规则：顶层与嵌套混合、无 image 快速路径、字符串
// content。
func TestContentImages(t *testing.T) {
	png1 := pngBytes(t, 2, 2)
	tests := []struct {
		name    string
		content string
		want    int  // image 块数
		wantOK  bool // contentImages 的 ok（块数组形态）
	}{
		{
			name:   "tool_result 嵌套一张图",
			wantOK: true,
			content: `[{"type":"tool_result","tool_use_id":"t1","content":[` +
				imageSourceJSON(t, png1, "image/png") + `]}]`,
			want: 1,
		},
		{
			name:   "顶层 image 块与嵌套混合按文档序",
			wantOK: true,
			content: `[` + imageSourceJSON(t, png1, "image/png") + `,` +
				`{"type":"tool_result","content":[` + imageSourceJSON(t, png1, "image/png") + `]},` +
				`{"type":"text","text":"附言"}]`,
			want: 2,
		},
		{
			name:    "纯文本无图（快速路径：ok=false 表示无块数组解析）",
			wantOK:  false,
			content: `[{"type":"text","text":"普通结果"},{"type":"tool_result","content":"ok"}]`,
			want:    0,
		},
		{
			name:    "字符串形态 content 无图",
			content: `"普通文本"`,
			want:    0,
			wantOK:  false,
		},
		{
			name:    "畸形 JSON 无图",
			content: `{"broken`,
			want:    0,
			wantOK:  false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			imgs, ok := contentImages(json.RawMessage(tc.content))
			assert.Equal(t, tc.wantOK, ok)
			assert.Len(t, imgs, tc.want)
			for _, img := range imgs {
				assert.Equal(t, "image/png", img.MediaType)
			}
		})
	}
	// 全程无图时快速路径直接 false。
	imgs, ok := contentImages(json.RawMessage(`"普通文本"`))
	assert.False(t, ok)
	assert.Empty(t, imgs)
}

// TestImageMetaOf 宽高/字节/sha256 与解码后字节对得上；垃圾 base64 宽高为
// 0；GIF 也能解出头。
func TestImageMetaOf(t *testing.T) {
	png1 := pngBytes(t, 3, 5)
	meta := imageMetaOf(imageBlock{MediaType: "image/png", Data: base64.StdEncoding.EncodeToString(png1)})
	assert.Equal(t, 3, meta.Width)
	assert.Equal(t, 5, meta.Height)
	assert.Equal(t, len(png1), meta.Bytes)
	assert.Equal(t, sha256HexOf(png1), meta.SHA256)
	assert.Equal(t, "png", meta.Format)

	gifImg := image.NewPaletted(image.Rect(0, 0, 4, 4), color.Palette{color.RGBA{A: 255}})
	var gifBuf bytes.Buffer
	require.NoError(t, gif.Encode(&gifBuf, gifImg, nil))
	metaGIF := imageMetaOf(imageBlock{MediaType: "image/gif", Data: base64.StdEncoding.EncodeToString(gifBuf.Bytes())})
	assert.Equal(t, 4, metaGIF.Width)
	assert.Equal(t, "gif", metaGIF.Format)

	jpg := jpegBytes(t, 8, 6)
	metaJPG := imageMetaOf(imageBlock{MediaType: "image/jpeg", Data: base64.StdEncoding.EncodeToString(jpg)})
	assert.Equal(t, 8, metaJPG.Width)
	assert.Equal(t, 6, metaJPG.Height)
	assert.Equal(t, "jpeg", metaJPG.Format)

	// 垃圾 base64：宽高 0，字节与 sha256 按解码所得（空）。
	bad := imageMetaOf(imageBlock{MediaType: "image/png", Data: "!!!!not-base64!!!!"})
	assert.Zero(t, bad.Width)
	assert.Zero(t, bad.Height)
	assert.Zero(t, bad.Bytes)
}

// TestValidTranscriptKey 记录文件键校验（防路径穿越）。
func TestValidTranscriptKey(t *testing.T) {
	assert.True(t, validTranscriptKey("11111111-2222-4333-8444-555555555555"))
	assert.True(t, validTranscriptKey("a-b-C"))
	valid := strings.Repeat("a", 64)
	assert.True(t, validTranscriptKey(valid))
	assert.False(t, validTranscriptKey(""))
	assert.False(t, validTranscriptKey(strings.Repeat("a", 65)))
	assert.False(t, validTranscriptKey("../etc/passwd"))
	assert.False(t, validTranscriptKey("a/b"))
	assert.False(t, validTranscriptKey("a b"))
	assert.False(t, validTranscriptKey("a\\b"))
	assert.False(t, validTranscriptKey("键"))
}

// TestImagePlaceholder_SelfCheckBlocksBadLocator 定位材料不合服务端契约
// （line 不是 36 位 uuid）：不出占位（空串）——坏占位会被服务器整帧拒掉
// messages.append 且水位不前进（票 54 审查发现）。
func TestImagePlaceholder_SelfCheckBlocksBadLocator(t *testing.T) {
	png1 := pngBytes(t, 2, 2)
	meta := imageMetaOf(imageBlock{MediaType: "image/png", Data: base64.StdEncoding.EncodeToString(png1)})
	assert.Empty(t, imagePlaceholder("sid", "not-a-uuid", 0, meta), "line 非 36 位 uuid：无占位")
	assert.Empty(t, imagePlaceholder("sid/../x", "11111111-2222-4333-8444-555555555555", 0, meta), "sid 越词汇：无占位")
	assert.NotEmpty(t, imagePlaceholder("sid", "11111111-2222-4333-8444-555555555555", 0, meta), "合契约的照常产出")
}

// TestImagePlaceholderJSON 占位 JSON：键序、缺省媒体类型、可解回结构。
func TestImagePlaceholderJSON(t *testing.T) {
	png1 := pngBytes(t, 390, 844)
	meta := imageMetaOf(imageBlock{MediaType: "image/png", Data: base64.StdEncoding.EncodeToString(png1)})
	raw := imagePlaceholder("sid-1", "11111111-2222-4333-8444-555555555555", 0, meta)
	assert.Contains(t, raw, `"v":1`)
	// 键序（plan §2.1）：v, sid, line, n, w, h, bytes, type, sha256。
	assert.Less(t, strings.Index(raw, `"v":1`), strings.Index(raw, `"sid":`))
	assert.Less(t, strings.Index(raw, `"sid":`), strings.Index(raw, `"line":`))
	assert.Less(t, strings.Index(raw, `"line":`), strings.Index(raw, `"n":`))
	assert.NotContains(t, raw, base64.StdEncoding.EncodeToString(png1)[:40], "占位里没有图片数据")

	var ph imagePlaceholderView
	require.NoError(t, json.Unmarshal([]byte(raw), &ph))
	assert.Equal(t, 1, ph.V)
	assert.Equal(t, "sid-1", ph.SID)
	assert.Equal(t, "11111111-2222-4333-8444-555555555555", ph.Line)
	assert.Equal(t, 0, ph.N)
	assert.Equal(t, 390, ph.W)
	assert.Equal(t, 844, ph.H)
	assert.Equal(t, len(png1), ph.Bytes)
	assert.Equal(t, "image/png", ph.Type)
	assert.Equal(t, sha256HexOf(png1), ph.SHA256)

	// 媒体类型缺省 application/octet-stream。
	meta.MediaType = ""
	raw2 := imagePlaceholder("sid", "11111111-2222-4333-8444-555555555555", 2, meta)
	var ph2 imagePlaceholderView
	require.NoError(t, json.Unmarshal([]byte(raw2), &ph2))
	assert.Equal(t, "application/octet-stream", ph2.Type)
}
