// 预览图生成的用例（票 54，spec 决策 61）：小图原样、超边/超字节缩到长边
// 1600 转 JPEG、解不了的格式与带方向的 JPEG 退回原字节、盒式缩放与 EXIF 方
// 向解析、有界缓存。图片一律测试内用标准库生成，不落任何文件。
package main

import (
	"bytes"
	crand "crypto/rand"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gradientImage 生成 w×h 的渐变位图（测试夹具）。
func gradientImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 7), G: uint8(y * 5), B: 128, A: 255})
		}
	}
	return img
}

// pngOf / jpegOf 把位图编码成字节。
func pngOf(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func jpegOf(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}))
	return buf.Bytes()
}

// bigPng 制造“尺寸小但字节大”的 PNG（>512KiB）：随机噪声不可压。
func bigPng(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	raw := make([]byte, w*h*4)
	_, err := crand.Read(raw)
	require.NoError(t, err)
	for i := 0; i < w*h; i++ {
		img.Pix[i*4+3] = 255 // 不透明
	}
	copy(img.Pix[0:w*h*4], raw)
	return pngOf(t, img)
}

// exifApp1Segment 拼一个 APP1 Exif 段（大端 TIFF，IFD0 里只有 orientation
// 标签），返回从 marker 起的完整段。
func exifApp1Segment(t *testing.T, orientation int) []byte {
	t.Helper()
	// TIFF：MM + 魔数 42 + IFD0 偏移 8 + IFD（1 条目：orientation SHORT）+
	// next IFD 偏移 0。
	var tiff bytes.Buffer
	tiff.WriteString("MM") // 大端
	_ = binary.Write(&tiff, binary.BigEndian, uint16(42))
	_ = binary.Write(&tiff, binary.BigEndian, uint32(8)) // IFD0 偏移
	_ = binary.Write(&tiff, binary.BigEndian, uint16(1)) // 1 个条目
	// 条目：tag 0x0112（orientation）、type 3（SHORT）、count 1、值 2 字节。
	_ = binary.Write(&tiff, binary.BigEndian, uint16(0x0112))
	_ = binary.Write(&tiff, binary.BigEndian, uint16(3))
	_ = binary.Write(&tiff, binary.BigEndian, uint32(1))
	_ = binary.Write(&tiff, binary.BigEndian, uint16(orientation))
	_ = binary.Write(&tiff, binary.BigEndian, uint16(0)) // 补齐 4 字节
	_ = binary.Write(&tiff, binary.BigEndian, uint32(0)) // next IFD 偏移

	var payload bytes.Buffer
	payload.WriteString("Exif\x00\x00")
	payload.Write(tiff.Bytes())

	seg := append([]byte{0xFF, 0xE1}, make([]byte, 2)...)
	binary.BigEndian.PutUint16(seg[2:4], uint16(2+len(payload.Bytes())))
	return append(seg, payload.Bytes()...)
}

// TestBuildPreview_PassthroughSmall 100×100 的小 PNG 原字节透传。
func TestBuildPreview_PassthroughSmall(t *testing.T) {
	data := pngOf(t, gradientImage(100, 100))
	out, outType, pass := buildPreview(data, "image/png")
	assert.True(t, pass)
	assert.Equal(t, "image/png", outType)
	assert.Equal(t, data, out, "小图原字节透传")
}

// TestBuildPreview_DownscalesTo1600 长边超过 1600：缩到 1600 并转 JPEG。
func TestBuildPreview_DownscalesTo1600(t *testing.T) {
	data := pngOf(t, gradientImage(3200, 200))
	out, outType, pass := buildPreview(data, "image/png")
	assert.False(t, pass)
	assert.Equal(t, "image/jpeg", outType)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(out))
	require.NoError(t, err)
	assert.Equal(t, 1600, cfg.Width)
	assert.Equal(t, 100, cfg.Height)
}

// TestBuildPreview_PreviewWhenOverBytes 尺寸小但字节超 512KiB：同样转预览。
func TestBuildPreview_PreviewWhenOverBytes(t *testing.T) {
	data := bigPng(t, 600, 600)
	require.Greater(t, len(data), 512<<10, "夹具必须真的超 512KiB")
	_, outType, pass := buildPreview(data, "image/png")
	assert.False(t, pass)
	assert.Equal(t, "image/jpeg", outType)
}

// TestBuildPreview_UndecodablePassthrough 解不了的格式：原字节透传。
func TestBuildPreview_UndecodablePassthrough(t *testing.T) {
	webp := []byte("RIFFxxxxWEBPVP8 \x00\x01\x02\x03")
	out, outType, pass := buildPreview(webp, "image/webp")
	assert.True(t, pass)
	assert.Equal(t, "image/webp", outType)
	assert.Equal(t, webp, out)
}

// TestBuildPreview_EXIFOrientedJPEGPassthrough 带方向信息的 JPEG：预览退
// 回原字节（不做旋转，票 54 评论 5 的从宽口径）。
func TestBuildPreview_EXIFOrientedJPEGPassthrough(t *testing.T) {
	jpg := jpegOf(t, gradientImage(3200, 200))
	withExif := append(append([]byte{}, jpg[:2]...), exifApp1Segment(t, 6)...)
	withExif = append(withExif, jpg[2:]...)
	out, _, pass := buildPreview(withExif, "image/jpeg")
	assert.True(t, pass, "带方向的 JPEG 不缩（缩了会转错）")
	assert.Equal(t, withExif, out)
}

// TestBuildPreview_GIFSmallPassthrough 小 GIF 原样透传。
func TestBuildPreview_GIFSmallPassthrough(t *testing.T) {
	g := image.NewPaletted(image.Rect(0, 0, 50, 50), color.Palette{color.RGBA{A: 255}})
	var buf bytes.Buffer
	require.NoError(t, gif.Encode(&buf, g, nil))
	out, outType, pass := buildPreview(buf.Bytes(), "image/gif")
	assert.True(t, pass)
	assert.Equal(t, "image/gif", outType)
	assert.Equal(t, buf.Bytes(), out)
}

// TestResizeBox 盒式缩放：2×2→1×1 取均值；透明像素合成到白底；输出尺寸。
func TestResizeBox(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	// 左上红、右上绿、左下蓝（均不透明）、右下全透明。
	img.Set(0, 0, color.RGBA{R: 200, G: 0, B: 0, A: 255})
	img.Set(1, 0, color.RGBA{R: 0, G: 100, B: 0, A: 255})
	img.Set(0, 1, color.RGBA{R: 0, G: 0, B: 60, A: 255})
	img.Set(1, 1, color.RGBA{R: 0, G: 0, B: 0, A: 0})

	dst := resizeBox(img, 1, 1)
	require.NotNil(t, dst)
	assert.Equal(t, image.Rect(0, 0, 1, 1), dst.Bounds())
	r, g, b, a := dst.At(0, 0).RGBA() // 16 位值，期望值同乘 257 近似——用 8 位断言
	r8, g8, b8, a8 := uint8(r>>8), uint8(g>>8), uint8(b>>8), uint8(a>>8)
	// 红通道：均值 = (200+0+0+0 + (255·4 − (255+255+255+0)))/4 = (200+255)/4 ≈ 114
	assert.InDelta(t, uint8(114), r8, 2)
	// 绿通道：(0+100+0+0 + 255)/4 ≈ 89
	assert.InDelta(t, uint8(89), g8, 2)
	// 蓝通道：(0+0+60+0 + 255)/4 ≈ 79
	assert.InDelta(t, uint8(79), b8, 2)
	assert.InDelta(t, uint8(255), a8, 1, "透明像素合到白底后仍输出不透明 JPEG 底")

	// 半透明像素只预乘一次（票 54 审查）：NRGBA (200,0,0,128) 的预乘红
	// = 200·128/255 ≈ 100，合到白底 = 100 + (255−128) = 227；双重预乘会算
	// 出 ≈ 177 的偏暗值。
	half := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	half.SetNRGBA(0, 0, color.NRGBA{R: 200, A: 128})
	halfDst := resizeBox(half, 1, 1)
	hr, _, _, _ := halfDst.At(0, 0).RGBA()
	assert.InDelta(t, uint8(227), uint8(hr>>8), 2, "A=128 的像素只预乘一次")
}

// TestJPEGEXIFOrientation EXIF 方向解析：无 EXIF → 0；orientation=1/6。
func TestJPEGEXIFOrientation(t *testing.T) {
	jpg := jpegOf(t, gradientImage(4, 4))
	assert.Zero(t, jpegEXIFOrientation(jpg), "无 APP1 Exif → 0")

	or1 := append(append([]byte{}, jpg[:2]...), exifApp1Segment(t, 1)...)
	assert.Equal(t, 1, jpegEXIFOrientation(append(or1, jpg[2:]...)))

	or6 := append(append([]byte{}, jpg[:2]...), exifApp1Segment(t, 6)...)
	assert.Equal(t, 6, jpegEXIFOrientation(append(or6, jpg[2:]...)))

	// 裸 SOI：0。
	assert.Zero(t, jpegEXIFOrientation([]byte{0xFF, 0xD8}))
}

// TestPreviewCache 缓存：命中、条数/字节上限淘汰、TTL 淘汰。
func TestPreviewCache(t *testing.T) {
	c := newPreviewCache(2, 10<<20, time.Hour)
	d1 := make([]byte, 100)
	d2 := make([]byte, 200)
	d3 := make([]byte, 300)
	c.put("k1", previewResult{data: d1, mediaType: "image/png", passthrough: true})
	c.put("k2", previewResult{data: d2, mediaType: "image/png", passthrough: true})
	if hit, ok := c.get("k1"); assert.True(t, ok, "k1 应命中") {
		assert.True(t, hit.passthrough)
	}
	// 条数上限：第 3 条进来，最早的 k1 淘汰。
	c.put("k3", previewResult{data: d3, mediaType: "image/png", passthrough: false})
	_, ok := c.get("k1")
	assert.False(t, ok, "最旧的 k1 被淘汰")
	_, ok = c.get("k3")
	assert.True(t, ok)

	// 字节上限：上限 450B，放 300B+200B（合计 500 超 450）时最旧条目先走。
	c2 := newPreviewCache(8, 450, time.Hour)
	c2.put("a", previewResult{data: d3, passthrough: false})
	c2.put("b", previewResult{data: d2, passthrough: false})
	_, ok = c2.get("a")
	assert.False(t, ok, "字节超限淘汰最旧条目")
	_, ok = c2.get("b")
	assert.True(t, ok)

	// TTL 淘汰。
	c3 := newPreviewCache(8, 10<<20, 20*time.Millisecond)
	c3.put("t", previewResult{data: d1, passthrough: true})
	time.Sleep(60 * time.Millisecond)
	_, ok = c3.get("t")
	assert.False(t, ok, "TTL 过期淘汰")

	// get 返回的内容与放入一致（不可变约定：插入后不再改动）。
	c4 := newPreviewCache(4, 10<<20, time.Hour)
	c4.put("x", previewResult{data: []byte("hello"), passthrough: true})
	if hit, ok := c4.get("x"); assert.True(t, ok) {
		assert.Equal(t, "hello", string(hit.data))
	}
}
