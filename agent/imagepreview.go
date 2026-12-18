// 预览图生成（票 54，spec 决策 61）：长边超过 1600px 或超过 512KiB 的
// PNG/JPEG/GIF 解码后缩到长边 1600、转 JPEG（质量 80）；小图原样当预览；
// 解不了的格式（WebP 等）与带方向信息的 JPEG，预览退回原图本身。只用标准
// 库，电脑上不落任何文件；同一张图的预览结果在内存里做有上限的短时缓存。
//
// CPU/内存界（每次取图）：1080p 截图（2MP）解码约 8MiB、缩放+编码 20–40ms；
// 40MP 护栏上限约 160MiB 解码、约 0.5s；并发 2 时峰值可控，缓存合计 ≤32MiB。
package main

import (
	"bytes"
	"image"
	"image/jpeg"
	"sync"
	"time"
)

// 预览的阈值与缓存上限（票 54 评论 4：常量不进 YAML）。
const (
	imagePreviewMaxEdge        = 1600
	imagePreviewMaxSourceBytes = 512 << 10
	imagePreviewJPEGQuality    = 80
	// maxPreviewDecodePixels 是解码像素护栏：PNG 最坏 4B/像素，40MP ≈
	// 160MiB 解码内存——超护栏的图不缩，预览退回原图。
	maxPreviewDecodePixels = 40_000_000
	// maxPreviewSourceWidth 是缩放累加器的宽度护栏（票 54 审查）：盒式缩放
	// 的列累加缓冲随源宽线性增长，40000000×1 的图能绕过像素护栏吃 1GiB+
	// ——源宽超过它直接透传（预览受原图上限约束，见 imagefetch.go）。
	maxPreviewSourceWidth = 16384

	previewCacheMaxEntries = 32
	previewCacheMaxBytes   = 32 << 20
	previewCacheTTL        = 10 * time.Minute
)

// previewResult 是一次预览的产物（或“透传”标记——预览即原字节）。
type previewResult struct {
	data        []byte
	mediaType   string
	passthrough bool
}

// buildPreview 生成预览：按决策 61 的口径缩图/透传。
func buildPreview(data []byte, mediaType string) ([]byte, string, bool) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return data, mediaType, true // 解不了：透传（WebP 等）
	}
	long := cfg.Width
	if cfg.Height > long {
		long = cfg.Height
	}
	if len(data) <= imagePreviewMaxSourceBytes && long <= imagePreviewMaxEdge {
		return data, mediaType, true // 小图：原样当预览
	}
	// 带方向信息的 JPEG：标准库解码不应用方向，缩了会转错——退回原图。
	if format == "jpeg" && isExifOriented(data) {
		return data, mediaType, true
	}
	if cfg.Width*cfg.Height > maxPreviewDecodePixels || cfg.Width > maxPreviewSourceWidth {
		return data, mediaType, true // 内存护栏（总像素 / 累加器宽度）
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data, mediaType, true
	}
	dw, dh := scaledDims(cfg.Width, cfg.Height, imagePreviewMaxEdge)
	dst := resizeBox(img, dw, dh)
	if dst == nil {
		return data, mediaType, true
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: imagePreviewJPEGQuality}); err != nil {
		return data, mediaType, true
	}
	return buf.Bytes(), "image/jpeg", false
}

// isExifOriented 报告 JPEG 是否带非 1 的 EXIF 方向。
func isExifOriented(data []byte) bool {
	o := jpegEXIFOrientation(data)
	return o >= 2 && o <= 8
}

// scaledDims 计算长边压到 maxEdge 的目标尺寸（至少 1px，只缩不放）。
func scaledDims(w, h, maxEdge int) (int, int) {
	long := w
	if h > long {
		long = h
	}
	if long <= maxEdge {
		return w, h
	}
	dw := w * maxEdge / long
	dh := h * maxEdge / long
	if dw < 1 {
		dw = 1
	}
	if dh < 1 {
		dh = 1
	}
	return dw, dh
}

// previewCache 是预览结果的有界 LRU-ish 缓存：键 = 原字节 sha256（取图时
// 已算）；条目按插入序淘汰最旧；合计字节与条数双重上限；TTL 过期淘汰。
// get 返回的切片只读（插入后不再改动——不可变原则）。不落任何文件。
type previewCache struct {
	mu        sync.Mutex
	max       int
	bytes     int
	ttl       time.Duration
	entries   []previewEntry
	totalSize int
}

type previewEntry struct {
	key   string
	value previewResult
	size  int
	at    time.Time
}

// newPreviewCache 构造缓存（上限与 TTL 可注入，测试收窄）。
func newPreviewCache(maxEntries int, maxBytes int, ttl time.Duration) *previewCache {
	return &previewCache{max: maxEntries, bytes: maxBytes, ttl: ttl}
}

// get 取缓存命中。
func (c *previewCache) get(key string) (previewResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for i := range c.entries {
		if c.entries[i].key != key {
			continue
		}
		if now.Sub(c.entries[i].at) > c.ttl {
			c.removeAt(i)
			return previewResult{}, false
		}
		return c.entries[i].value, true
	}
	return previewResult{}, false
}

// put 放入（或刷新）一条；超上限按插入序淘汰最旧。
func (c *previewCache) put(key string, value previewResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	size := len(value.data)
	if size > c.bytes {
		return // 单条就超上限：不缓存
	}
	now := time.Now()
	// 已有同键条目：刷新（不重复占位）。
	for i := range c.entries {
		if c.entries[i].key == key {
			c.totalSize -= c.entries[i].size
			c.entries[i].value = value
			c.entries[i].size = size
			c.entries[i].at = now
			c.totalSize += size
			return
		}
	}
	c.entries = append(c.entries, previewEntry{key: key, value: value, size: size, at: now})
	c.totalSize += size
	for (len(c.entries) > c.max || c.totalSize > c.bytes) && len(c.entries) > 0 {
		c.removeAt(0)
	}
}

// removeAt 摘除第 i 条（字节记账同步回退）。
func (c *previewCache) removeAt(i int) {
	c.totalSize -= c.entries[i].size
	c.entries = append(c.entries[:i], c.entries[i+1:]...)
}
