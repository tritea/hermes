// 实时图片的契约（票 54，ADR-0015，spec 决策 60–64）：帧词汇、常量与占位
// 结构。本文件是服务器与远程助手两侧的单一事实源——阶段 0 由服务端落地，
// 之后两侧只读不改；契约改动只允许“增字段”（占位加字段必须升 Version）。
//
// 流程：远程对话里的图片在服务器只留一条 content_type=image 的占位消息
// （加密存定位与尺寸，不含任何图片字节）；网页要看的图经 image.fetch →
// image.chunk（带 image.ack 窗口流控，image.cancel 中止）从远程助手所在
// 电脑的会话记录文件现取，服务器只转发、不落盘。图片字节永远不进
// messages.append——占位防线在 handleAppend（ADR-0015）。
package agentserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// 实时图片的帧词汇（只增不改）。image.fetch/image.ack/image.cancel 是
// 服务器→代理的指令，image.chunk 是代理→服务器的数据块——与代理其余出站
// 帧共用连接内 seq（ADR-0013 严格水位），分块不进代理的无界出站队列
// （断线即中止、不补发，plan §3.2）。
const (
	FrameImageFetch  = "image.fetch"  // 服务器→代理：取一张图（定位 + 变体）
	FrameImageChunk  = "image.chunk"  // 代理→服务器：一块数据或终止错误
	FrameImageAck    = "image.ack"    // 服务器→代理：某块已写给网页
	FrameImageCancel = "image.cancel" // 服务器→代理：网页断开/超时，中止
)

// 取图变体的封闭词汇（只增不改）：preview 是电脑上现缩的长边 ≤1600 预览，
// original 是记录里的原字节。
const (
	ImageVariantPreview  = "preview"
	ImageVariantOriginal = "original"
)

// 实时图片的常量（不进 YAML，与本仓库惯例一致）。分块是 3 的倍数：块内独立
// base64 补齐后恰 512 KiB，远低于服务端 4 MiB 读上限（AgentReadLimit，见
// TestImageChunkRawBytes_FitsReadLimit）。块不取更大的原因（票 54 审查）：代理
// 侧每个分块在一次 WebSocket 写里写出，写得慢到撞上写超时会整条连接被拆掉
// （所有会话跟着掉线），块越小能容忍的上行越慢——512 KiB 配合 30 秒 live 写
// 超时，断连门槛约在 137 kbps。
const (
	// ImageChunkRawBytes 是 image.chunk 携带的原始数据块大小（代理侧切片步长；
	// 服务端逐块转发，对块大小无假设，只要求 index 连续）。
	ImageChunkRawBytes = 384 << 10
	// ImageOriginalMaxBytes 是原图变体的解码后字节上限（超过只提供预览）。
	ImageOriginalMaxBytes = 25 << 20
	// ImagePreviewMaxEdge 是预览的长边上限（代理侧缩放目标）。
	ImagePreviewMaxEdge = 1600
	// ImagePreviewMaxSourceBytes 是“小图原样当预览”的源字节上限。
	ImagePreviewMaxSourceBytes = 512 << 10
	// ImagePreviewJPEGQuality 是代理侧预览 JPEG 的编码质量。
	ImagePreviewJPEGQuality = 80
	// ImageFetchWindow 是在途块数窗口：代理只有收到 image.ack 才发下一块。
	ImageFetchWindow = 2
	// ImagePlaceholderMaxBytes 是 content_type=image 消息的 text 上限：
	// 防止有 bug 的代理把图片字节塞进服务器（ADR-0015）。
	ImagePlaceholderMaxBytes = 1024
	// ImageFirstChunkTimeout 是等待代理首块的预算（超时 504）。
	ImageFirstChunkTimeout = 15 * time.Second
	// ImageChunkIdleTimeout 是两块之间的空闲预算（代理读盘/缩放卡死兜底）。
	ImageChunkIdleTimeout = 15 * time.Second
	// ImageMaxDuration 是单次取图的总预算。
	ImageMaxDuration = 5 * time.Minute
	// ImageChunkWriteTimeout 是单块写出的截止（审查 #3）：停止读取的网页
	// 客户端不能把 handler 连同名额占住几分钟。
	ImageChunkWriteTimeout = 30 * time.Second
	// ImageFetchPerUser / ImageFetchPerAgent 是取图并发上限（按用户、按远程
	// 助手各一道），超出先等 1 秒再回 429。
	ImageFetchPerUser  = 2
	ImageFetchPerAgent = 2
)

// image.chunk 的 error 键封闭词汇（只增不改）：data 为空的终止帧。
// folder_not_allowed / agent_paused / mode_off / rate_limited / invalid_frame /
// internal 复用代理拒绝词汇（reject.go）。
const (
	// ErrImageNotFoundAgent：文件/行/块不在，或 sha256 不符。
	ErrImageNotFoundAgent = "image_not_found"
	// ErrImageTooLargeAgent：原图超过 ImageOriginalMaxBytes（代理侧兜底）。
	ErrImageTooLargeAgent = "image_too_large"
	// ErrImageBusyAgent：代理侧取图并发上限（同时 2）。
	ErrImageBusyAgent = "busy"
)

// IsValidImageVariant 报告变体是否在封闭词汇内。
func IsValidImageVariant(v string) bool {
	switch v {
	case ImageVariantPreview, ImageVariantOriginal:
		return true
	}
	return false
}

// imagePlaceholderSIDPattern 是占位 sid 的格式防线：记录文件键（claude 会话
// ID）只允许字母数字与连字符——sid 会被拼进代理侧的记录文件路径，服务器
// 不可信（防路径穿越）。
var imagePlaceholderSIDPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// imagePlaceholderSHA256Pattern 是解码后字节 sha256 的格式：64 位小写 hex。
var imagePlaceholderSHA256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ImagePlaceholder 是 content_type=image 消息的占位（agent_messages.text，
// 记录级加密，不含任何图片数据）。字段顺序即 JSON() 的键序，两侧按线上
// 形态对拍（TestImagePlaceholderJSON_RoundTrip）；封闭 JSON——加字段必须
// 升 Version（ParseImagePlaceholder 用 DisallowUnknownFields）。
type ImagePlaceholder struct {
	Version   int    `json:"v"`      // 版本，恒 1
	SID       string `json:"sid"`    // 记录文件键（claude 会话 ID，^[A-Za-z0-9-]{1,64}$）
	Line      string `json:"line"`   // 记录行 uuid（36 字符）
	Index     int    `json:"n"`      // 该行 message.content 里图片块的序号（0 起，文档顺序）
	Width     int    `json:"w"`      // 像素；解不出文件头时 0
	Height    int    `json:"h"`      // 像素；解不出文件头时 0
	Bytes     int    `json:"bytes"`  // 解码后字节数
	MediaType string `json:"type"`   // 记录里的 media_type；缺省 application/octet-stream
	SHA256    string `json:"sha256"` // 解码后字节的 sha256（64 位小写 hex）
}

// 占位解析/构造的边界（plan §2.1）。
const (
	imagePlaceholderMaxRawBytes = 1024
	imagePlaceholderVersion     = 1
	imagePlaceholderLineLen     = 36 // 记录行 uuid 的长度
	ImageDefaultMediaType       = "application/octet-stream"
)

// Validate 校验占位的取值：版本、sid/line/sha256 格式与非负数值。解析与
// 构造两侧都用它（单一防线，两入口共用）。
func (p ImagePlaceholder) Validate() error {
	if p.Version != imagePlaceholderVersion {
		return fmt.Errorf("占位版本必须是 %d，得到 %d", imagePlaceholderVersion, p.Version)
	}
	if !imagePlaceholderSIDPattern.MatchString(p.SID) {
		return fmt.Errorf("占位 sid %q 不符合 ^[A-Za-z0-9-]{1,64}$", p.SID)
	}
	if len(p.Line) != imagePlaceholderLineLen {
		return fmt.Errorf("占位 line 必须是 %d 字符的记录行 uuid，得到 %d 字符", imagePlaceholderLineLen, len(p.Line))
	}
	for _, r := range p.Line {
		hexOrDash := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') || r == '-'
		if !hexOrDash {
			return fmt.Errorf("占位 line %q 含 uuid 之外的字符", p.Line)
		}
	}
	if !imagePlaceholderSHA256Pattern.MatchString(p.SHA256) {
		return fmt.Errorf("占位 sha256 %q 不是 64 位小写 hex", p.SHA256)
	}
	if p.Index < 0 {
		return fmt.Errorf("占位块序号为负：%d", p.Index)
	}
	if p.Bytes < 0 {
		return fmt.Errorf("占位字节数为负：%d", p.Bytes)
	}
	if p.Width < 0 || p.Height < 0 {
		return fmt.Errorf("占位宽高为负：%dx%d", p.Width, p.Height)
	}
	return nil
}

// JSON 按契约键序（v,sid,line,n,w,h,bytes,type,sha256）序列化占位；空
// 媒体类型按缺省补齐。产物必须能被 ParseImagePlaceholder 原样解析（两侧
// 契约在测试里对拍）。
func (p ImagePlaceholder) JSON() string {
	if p.MediaType == "" {
		p.MediaType = ImageDefaultMediaType
	}
	raw, err := json.Marshal(p)
	if err != nil {
		// 结构体字段全是可序列化类型，这里到不了；防御性兜底。
		return ""
	}
	return string(raw)
}

// ParseImagePlaceholder 严格解析占位 JSON：整体 ≤ 1024 字节、封闭字段
// （未知字段拒绝）、格式与非负校验（Validate）。服务器在 messages.append
// 入口与取图入口各调一次——两处共用同一防线。
func ParseImagePlaceholder(raw string) (ImagePlaceholder, error) {
	var p ImagePlaceholder
	if len(raw) > imagePlaceholderMaxRawBytes {
		return p, fmt.Errorf("占位 %d 字节超过上限 %d", len(raw), imagePlaceholderMaxRawBytes)
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, fmt.Errorf("占位 JSON 解析失败: %w", err)
	}
	if dec.More() {
		return p, errors.New("占位 JSON 带有尾部数据")
	}
	if p.MediaType == "" {
		p.MediaType = ImageDefaultMediaType
	}
	if err := p.Validate(); err != nil {
		return p, err
	}
	return p, nil
}

// validateImagePlaceholderText 是 messages.append 入口的占位防线（票 54）：
// content_type=image 的消息 text 必须是可解析的占位且落在字节上限内。
func validateImagePlaceholderText(text string) error {
	if len(text) > ImagePlaceholderMaxBytes {
		return fmt.Errorf("image 消息 %d 字节超过占位上限 %d", len(text), ImagePlaceholderMaxBytes)
	}
	if _, err := ParseImagePlaceholder(text); err != nil {
		return err
	}
	return nil
}
