// 图片块的解析与元数据（票 54）：三条上传路径（实时 stdout、历史回填、
// 监视器）共用的图片块枚举规则与占位生成。占位只含定位与元数据——宽高从
// base64 流的文件头读出（image.DecodeConfig，只读头部注册的 png/jpeg/gif）、
// 字节数与 sha256 经流式解码计算，图片字节本身永远不进上传通道（ADR-0015）。
//
// 枚举与序号 n 的口径（plan §2.2）：一行 message.content 的文档顺序——先数
// 顶层 image 块，再数各 tool_result.content[] 里的 image 块；取图方按同一
// 口径还原，两侧必须一字不差。
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"hash"
	"image"
	"io"
	"strings"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"

	// 解码器注册：占位宽高与预览都要读文件头（标准库，无第三方依赖）。
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
)

// 占位 JSON 的键序（plan §2.1：v, sid, line, n, w, h, bytes, type, sha256；
// 服务端按 DisallowUnknownFields 严格解析——字段名与顺序对拍两侧契约）。
type imagePlaceholderView struct {
	V      int    `json:"v"`
	SID    string `json:"sid"`
	Line   string `json:"line"`
	N      int    `json:"n"`
	W      int    `json:"w"`
	H      int    `json:"h"`
	Bytes  int    `json:"bytes"`
	Type   string `json:"type"`
	SHA256 string `json:"sha256"`
}

// imageBlock 是解析出来的一个图片块：media_type 与 base64 原文。Data 只在
// 解析协程里短暂存在，出上传枚举即丢弃。
type imageBlock struct {
	MediaType string
	Data      string
}

// imageMeta 是一张图的元数据（占位材料）。
type imageMeta struct {
	Width, Height, Bytes int
	MediaType            string
	SHA256               string
	// Format 是 DecodeConfig 认出的格式（png/jpeg/gif，解不出为空）。
	Format string
}

// contentImages 枚举 content 里的图片块（文档顺序，含 tool_result 嵌套）。
// 快速路径：不含 "image" 的 content 零解析成本（绝大多数行）。ok=false 表
// 示 content 不是块数组形态（字符串等）且无图。
func contentImages(content json.RawMessage) ([]imageBlock, bool) {
	if !bytes.Contains(content, []byte(`"image"`)) {
		return nil, false
	}
	blocks, ok := parseContentBlocks(content)
	if !ok {
		return nil, false
	}
	var out []imageBlock
	collectImages(blocks, &out, 0)
	return out, true
}

// collectImages 按文档顺序收集图片块；tool_result 的嵌套内容下探一层
// （CLI 实测只有一层；深度护栏防畸形嵌套）。
func collectImages(blocks []contentBlockView, out *[]imageBlock, depth int) {
	if depth > 2 || out == nil {
		return
	}
	for _, b := range blocks {
		if b.Type == "image" {
			// 计数口径（审查发现，三路上传与取图定位必须同一条规则）：
			// 只认 source.type=base64 的 image 块——其它 source 形态取图方
			// 无法按同一契约还原，计入只会让 n 错位。
			if img, ok := imageBlockOfSource(b.Source); ok {
				*out = append(*out, img)
			}
			continue
		}
		if b.Type == "tool_result" && len(b.Content) > 0 {
			nested, ok := parseContentBlocks(b.Content)
			if ok {
				collectImages(nested, out, depth+1)
			}
		}
	}
}

// imageBlockOfSource 从 image 块的 source 折出 imageBlock；只认
// source.type=base64（与 collectImages、claude.go、transcript.go 同一口径）。
func imageBlockOfSource(src *imageSource) (imageBlock, bool) {
	if src == nil || src.Type != "base64" {
		return imageBlock{}, false
	}
	return imageBlock{MediaType: src.MediaType, Data: src.Data}, true
}

// contentBlockView 是 content 块的最小解析视图（只看类型、图片 source 与
// tool_result 的嵌套 content）。
type contentBlockView struct {
	Type    string          `json:"type"`
	Source  *imageSource    `json:"source"`
	Content json.RawMessage `json:"content"`
}

// imageSource 是 image 块的 source（plan §1(a) 实测形态）。
type imageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

// parseContentBlocks 把 content 折成块视图：块数组形态原样解；其余形态
// （字符串/畸形）按无块处理。
func parseContentBlocks(content json.RawMessage) ([]contentBlockView, bool) {
	var blocks []contentBlockView
	if err := json.Unmarshal(content, &blocks); err != nil {
		return nil, false
	}
	return blocks, true
}

// metaReader 是带计数与 sha256 的读包装：DecodeConfig 读掉的头部字节也计入
// ——从解码器读出的每个字节都是图片字节。
type metaReader struct {
	r io.Reader
	h hash.Hash
	n int64
}

func (m *metaReader) Read(p []byte) (int, error) {
	n, err := m.r.Read(p)
	if n > 0 {
		m.h.Write(p[:n])
		m.n += int64(n)
	}
	return n, err
}

// imageMetaOf 从 base64 块计算占位元数据：宽高走 DecodeConfig（只读文件
// 头，解不出为 0——exotic 格式交给网页按 0 处理）；字节与 sha256 经流式
// 解码计算（不整块落地第二次）。垃圾 base64 返回宽高 0 与部分/空字节。
func imageMetaOf(b imageBlock) imageMeta {
	meta := imageMeta{MediaType: b.MediaType}
	dec := base64.NewDecoder(base64.StdEncoding, strings.NewReader(b.Data))
	mr := &metaReader{h: sha256.New(), r: dec}
	if cfg, format, err := image.DecodeConfig(mr); err == nil {
		meta.Width, meta.Height, meta.Format = cfg.Width, cfg.Height, format
	}
	_, _ = io.Copy(io.Discard, mr)
	meta.Bytes = int(mr.n)
	sum := mr.h.Sum(nil)
	meta.SHA256 = hex.EncodeToString(sum)
	return meta
}

// validTranscriptKey 报告 s 是否是合法的记录文件键（^[A-Za-z0-9-]{1,64}$，
// plan §2.1）：claudeSID 直接拼进文件路径，取图路径必须先过这道防穿越校验。
func validTranscriptKey(s string) bool {
	if len(s) < 1 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-':
		default:
			return false
		}
	}
	return true
}

// imagePlaceholder 产出占位 JSON（content_type=image 的 text，记录级加密，
// 不含任何图片数据）。媒体类型缺省 application/octet-stream（plan §2.1）。
// 产出前用 agentserver.ParseImagePlaceholder 自检（票 54 审查）：定位材料
// 不合服务端格式（sid 词汇、line 36 位 uuid）时返回空串——服务器会以
// invalid_frame 拒掉整帧 messages.append 且水位不前进，代理侧没有重发逻辑，
// 坏占位必须在出口拦下。调用方跳过空串。
func imagePlaceholder(sid, lineID string, n int, meta imageMeta) string {
	typ := meta.MediaType
	if typ == "" {
		typ = "application/octet-stream"
	}
	raw, err := json.Marshal(imagePlaceholderView{
		V:      1,
		SID:    sid,
		Line:   lineID,
		N:      n,
		W:      meta.Width,
		H:      meta.Height,
		Bytes:  meta.Bytes,
		Type:   typ,
		SHA256: meta.SHA256,
	})
	if err != nil {
		return "" // Marshal 固定结构不会失败；防御空串
	}
	if _, err := agentserver.ParseImagePlaceholder(string(raw)); err != nil {
		return "" // 定位材料不合契约（坏 uuid/键）：宁缺毋滥，不出坏占位
	}
	return string(raw)
}
