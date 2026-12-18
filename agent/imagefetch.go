// image.fetch 的取图编排（票 54，plan §3.2/A10）：服务器按占位定位（记录文
// 件键 + 行 uuid + 行内图片块序号）要求预览或原图，代理就地从本机记录文件
// 读出那一个块、按需生成预览、按原始 1.5MiB 分块经 SendLive 直写当前连接
// （不进出站队列、断线即弃），服务器逐块回 image.ack（窗口 2）构成背压，
// 取消走 image.cancel。图片字节只流经内存，不落任何文件（ADR-0015）。
//
// 策略门（票 54 评论 8）：帧校验 → 目录白名单 → mode=off → 急停 → 每小时
// 600 次 → 并发 2；任何拒绝只回一帧 image.chunk{error}（data 为空），日志
// 与审计只记 id/变体/字节数，不记数据。
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"crypto/sha256"
	"encoding/hex"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// 代理侧取图的内部参数（票 54 评论 4：常量不进 YAML；帧契约与分块上限的
// 权威值在 services/agentserver/image.go，两侧共享单一事实源）。
const (
	// imageFetchTotalTimeout 是单次取图的总预算（plan §3.2：代理侧 90 秒）。
	imageFetchTotalTimeout = 90 * time.Second
	// imageAckIdleTimeout 是等 ack 的空闲上限（没有 cancel 时靠它自行中止）。
	imageAckIdleTimeout = 20 * time.Second
	// imageFetchConcurrency 是代理侧同时进行的取图数（超出回 busy）。
	imageFetchConcurrency = 2
	// imageFetchHourlyLimit 是取图的滑动窗口上限（每小时，超出回
	// rate_limited）；负数关闭（测试逃生门）。
	imageFetchHourlyLimit = 600
	// imageFetchWindowMax 是服务器下发 window 的收敛上限（防御畸形帧）。
	imageFetchWindowMax = 8
	// 分块步长用契约常量 agentserver.ImageChunkRawBytes（单一事实源，服务端
	// 的 TestImageChunkRawBytes_FitsReadLimit 钉住它低于读上限）。
)

// imageRun 是一次进行中的取图：ack 投递通道（容量 = window，非阻塞投递）
// 与取消函数（image.cancel 立即生效）。
type imageRun struct {
	acks   chan int
	cancel context.CancelFunc
}

// imageRegistry 是取图的进程内状态：进行中的请求表（按 request_id）、并发
// 名额（带缓冲通道的信号量）与每小时滑动窗口。
type imageRegistry struct {
	mu    sync.Mutex
	runs  map[string]*imageRun
	slots chan struct{}
	times []time.Time
	limit int
}

// newImageRegistry 构造注册表；limit ≤ 0 用默认（600/小时），负数 = 不限。
func newImageRegistry(limit int) *imageRegistry {
	if limit == 0 {
		limit = imageFetchHourlyLimit
	}
	return &imageRegistry{
		runs:  map[string]*imageRun{},
		slots: make(chan struct{}, imageFetchConcurrency),
		limit: limit,
	}
}

// allow 滑动窗口判定（与 allowMessageRate 同形）：最近一小时内不足限额才
// 放行并记账。
func (r *imageRegistry) allow(now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.limit > 0 {
		keep := r.times[:0]
		for _, ts := range r.times {
			if now.Sub(ts) < time.Hour {
				keep = append(keep, ts)
			}
		}
		r.times = keep
		if len(r.times) >= r.limit {
			return false
		}
		r.times = append(r.times, now)
	}
	return true
}

// acquire 尝试占一个并发名额（不等待：超出即 busy）。
func (r *imageRegistry) acquire() bool {
	select {
	case r.slots <- struct{}{}:
		return true
	default:
		return false
	}
}

// release 归还名额。
func (r *imageRegistry) release() {
	<-r.slots
}

// register 登记进行中的取图。
func (r *imageRegistry) register(requestID string, run *imageRun) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runs[requestID] = run
}

// unregister 注销（取图收尾）。
func (r *imageRegistry) unregister(requestID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.runs, requestID)
}

// lookup 取进行中的取图（ack/cancel 的路由）。
func (r *imageRegistry) lookup(requestID string) *imageRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runs[requestID]
}

// LiveSender 是取图分块的直写通道（接口定义在使用方；*client.Client 实现）。
type LiveSender interface {
	SendLive(ctx context.Context, frame agentserver.Frame) error
}

// sendLive 直写一帧；上游不支持直写（测试假上游）时报 internal 语义的错误。
func (m *SessionManager) sendLive(ctx context.Context, frame agentserver.Frame) error {
	sender, ok := m.cfg.Upstream.(LiveSender)
	if !ok {
		return errors.New("upstream does not support SendLive")
	}
	return sender.SendLive(ctx, frame)
}

// sendImageError 回一帧终止错误（image.chunk{error}，data 为空）：取图路径
// 的任何失败只回这一帧；直写失败（离线）时放弃——服务器按自己的超时收敛。
func (m *SessionManager) sendImageError(requestID, code string) {
	if requestID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.sendLive(ctx, agentserver.Frame{
		Type:      agentserver.FrameImageChunk,
		RequestID: requestID,
		Error:     code,
	}); err != nil {
		m.cfg.Log.Warn("failed to send image error chunk", "request_id", requestID, "err", err)
	}
}

// auditImageFetch 落一条取图审计（成功与拒绝各一条；只记 id/变体/字节数）。
func (m *SessionManager) auditImageFetch(frame agentserver.Frame, reason string, bytes int) {
	entry := AuditEntry{
		Action:       "image.fetch",
		SessionRowID: frame.SessionRowID,
		ClientIP:     frame.ClientIP,
		Tool:         frame.Variant,
		Count:        bytes,
	}
	if reason != "" {
		entry.Reason = reason
	}
	m.cfg.Audit.Record(entry)
}

// handleImageFetch 处理 image.fetch：策略门逐道过，全过才进独立协程取图
// （与 handleResumableQuery 同样不堵读循环）。
func (m *SessionManager) handleImageFetch(frame agentserver.Frame) {
	reject := func(code string) {
		m.cfg.Log.Warn("image.fetch rejected", "request_id", frame.RequestID, "reason", code)
		m.auditImageFetch(frame, code, 0)
		// 独立协程发错误帧：SendLive 要拿的写锁可能被一个在传分块持有（拥
		// 塞上行下最长一个写超时），读循环绝不能在这里等——图片 B 被拒也不
		// 能拖住 permission.decision / session.stop 的处理。
		go m.sendImageError(frame.RequestID, code)
	}
	// 1) 帧校验：定位材料与变体词汇缺一不可（记录键直接拼路径，先过防穿
	// 越校验——服务器已被攻破也不能让代理读任意文件）。
	if frame.RequestID == "" || frame.LineID == "" || frame.ImageIndex < 0 ||
		!agentserver.IsValidImageVariant(frame.Variant) ||
		!validTranscriptKey(frame.ClaudeSessionID) {
		reject(imageErrInvalidFrame)
		return
	}
	// 2) 目录必须在允许的文件夹内（与 handleResumableQuery 同一做法——服务
	// 器永远不能命令代理读白名单外的目录）。
	if frame.Cwd == "" || !m.cwdAllowed(frame.Cwd) {
		reject(agentserver.AgentRejectFolderNotAllowed)
		return
	}
	// 3) mode=off：图片是电脑上的数据外流，只读指令也照常拒绝。
	if m.cfg.Security.Mode == SecurityModeOff {
		reject(agentserver.AgentRejectModeOff)
		return
	}
	// 4) 急停。
	if m.PauseCheck() {
		reject(agentserver.AgentRejectAgentPaused)
		return
	}
	// 5) 并发名额（同时 2，超出即 busy）——放在滑动窗口之前：busy 拒绝
	// 不该烧掉小时额度（审查发现）。
	if !m.images.acquire() {
		reject(agentserver.ErrImageBusyAgent)
		return
	}
	// 6) 每小时 600 次的滑动窗口。
	if !m.images.allow(m.cfg.Clock.Now()) {
		m.images.release()
		reject(agentserver.AgentRejectRateLimited)
		return
	}
	m.cfg.Log.Info("image.fetch accepted", "request_id", frame.RequestID,
		"variant", frame.Variant, "row_id", frame.SessionRowID)
	go m.runImageFetch(frame)
}

// handleImageAck 路由服务器的块确认：把 index 投进对应取图的 ack 通道（非
// 阻塞——窗口语义下通道满说明重复 ack，丢弃无害）。未知 request_id 是取消
// 后的迟到大 ack，记 Debug 丢弃。
func (m *SessionManager) handleImageAck(frame agentserver.Frame) {
	run := m.images.lookup(frame.RequestID)
	if run == nil {
		m.cfg.Log.Debug("image ack for unknown request dropped", "request_id", frame.RequestID)
		return
	}
	select {
	case run.acks <- frame.Index:
	default:
	}
}

// handleImageCancel 中止进行中的取图（网页断开/服务器超时）。
func (m *SessionManager) handleImageCancel(frame agentserver.Frame) {
	run := m.images.lookup(frame.RequestID)
	if run == nil {
		return
	}
	m.cfg.Log.Info("image.fetch cancelled", "request_id", frame.RequestID)
	run.cancel()
}

// locatedImage 是定位并解码出的一张图（原字节、媒体类型与 sha256——预览
// 缓存的键）。
type locatedImage struct {
	data      []byte
	mediaType string
	sha256    string
}

// runImageFetch 是一次取图的执行体（独立协程）：定位 → 变体选择 → 分块直
// 写。总预算 90 秒；失败只回一帧 image.chunk{error}。
func (m *SessionManager) runImageFetch(frame agentserver.Frame) {
	defer m.images.release()
	ctx, cancel := context.WithTimeout(context.Background(), imageFetchTotalTimeout)
	defer cancel()
	run := &imageRun{acks: make(chan int, agentserver.ImageFetchWindow), cancel: cancel}
	m.images.register(frame.RequestID, run)
	defer m.images.unregister(frame.RequestID)

	img, code := m.locateTranscriptImage(frame.Cwd, frame.ClaudeSessionID, frame.AltClaudeSessionID, frame.LineID, frame.ImageIndex)
	if code != "" {
		m.auditImageFetch(frame, code, 0)
		m.sendImageError(frame.RequestID, code)
		return
	}
	// 契约校验（帧上的可选 sha256 = 占位里的期望值）：解出的字节对不上即
	// image_not_found（数据与占位不再一致，宁可不发也不发错图）；旧服务端
	// 不带该字段时跳过比对（只增不改的兼容语义）。
	if frame.SHA256 != "" && frame.SHA256 != img.sha256 {
		m.cfg.Log.Warn("image fetch sha256 mismatch", "request_id", frame.RequestID)
		m.auditImageFetch(frame, agentserver.ErrImageNotFoundAgent, 0)
		m.sendImageError(frame.RequestID, agentserver.ErrImageNotFoundAgent)
		return
	}
	out, outType := img.data, img.mediaType
	if frame.Variant == agentserver.ImageVariantPreview {
		if hit, ok := m.previews.get(img.sha256); ok {
			// 预览：缓存命中直接用（缓存只收编码后的预览，见下）。
			out, outType = hit.data, hit.mediaType
		} else {
			preview, previewType, passthrough := buildPreview(img.data, img.mediaType)
			// 透传预览（解不了的格式/带方向的 JPEG/超护栏的图）就是原字节
			// 本身——同样受原图上限约束，否则一张 50MiB 的 WebP 会绕过
			// 25MiB 上限整张当“预览”送出（票 54 审查发现）。
			if passthrough && len(preview) > agentserver.ImageOriginalMaxBytes {
				m.auditImageFetch(frame, agentserver.ErrImageTooLargeAgent, 0)
				m.sendImageError(frame.RequestID, agentserver.ErrImageTooLargeAgent)
				return
			}
			out, outType = preview, previewType
			if !passthrough {
				// 只缓存编码产物（缩放后的 JPEG ≤ 数百 KiB）；透传的原图
				// 不占缓存（票 54 审查发现）。
				m.previews.put(img.sha256, previewResult{data: out, mediaType: outType})
			}
		}
	} else if len(img.data) > agentserver.ImageOriginalMaxBytes {
		// 原图超上限（代理侧兜底；服务器在占位字节数上已先行拒绝）。
		m.auditImageFetch(frame, agentserver.ErrImageTooLargeAgent, 0)
		m.sendImageError(frame.RequestID, agentserver.ErrImageTooLargeAgent)
		return
	}
	if err := m.chunkImage(ctx, frame, run, out, outType); err != nil {
		m.cfg.Log.Warn("image chunking aborted", "request_id", frame.RequestID, "err", err)
		m.auditImageFetch(frame, "send_failed", 0)
		return
	}
	m.auditImageFetch(frame, "", len(out))
}

// chunkImage 按 ImageChunkRawBytes（契约常量）切原始字节、base64 块内独立补齐后直写：
// 首块带 media_type/total_bytes，末块 last；窗口流控——index − 已 ack 的最大
// index ≤ window 才发下一块，等 ack 空闲超 20 秒自行中止。
func (m *SessionManager) chunkImage(ctx context.Context, req agentserver.Frame, run *imageRun, data []byte, mediaType string) error {
	window := req.Window
	if window <= 0 {
		window = agentserver.ImageFetchWindow
	}
	if window > imageFetchWindowMax {
		window = imageFetchWindowMax
	}
	total := len(data)
	acked := -1
	send := func(index, from, to int, last bool) error {
		frame := agentserver.Frame{
			Type:      agentserver.FrameImageChunk,
			RequestID: req.RequestID,
			Index:     index,
			Data:      base64.StdEncoding.EncodeToString(data[from:to]),
			Last:      last,
		}
		if index == 0 {
			// 首块带输出媒体类型与总字节数（服务器据此写响应头）。
			frame.MediaType = mediaType
			frame.TotalBytes = total
		}
		return m.sendLive(ctx, frame)
	}
	if total == 0 {
		return send(0, 0, 0, true) // 空图：单帧 last（防御路径）
	}
	index, offset := 0, 0
	for offset < total {
		// 窗口流控：在途块数不超过 window 才继续。
		for index-acked > window {
			select {
			case a := <-run.acks:
				if a > acked {
					acked = a
				}
			case <-ctx.Done():
				return fmt.Errorf("image fetch context: %w", ctx.Err())
			case <-time.After(imageAckIdleTimeout):
				return errors.New("image ack idle timeout")
			}
		}
		end := offset + agentserver.ImageChunkRawBytes
		if end > total {
			end = total
		}
		if err := send(index, offset, end, end == total); err != nil {
			return fmt.Errorf("send image chunk %d: %w", index, err)
		}
		offset = end
		index++
	}
	return nil
}

// locateTranscriptImage 按定位（cwd + 记录文件键 + 行 uuid + 块序号）找到并
// 解码那一个块。sid 的文件不存在时用 alt_claude_session_id 兜底再试一次
// （plan §2.2）；找不到文件/行/块、base64 损坏 → image_not_found。
// 取图只依赖 cwd 与记录文件，不依赖内存里的会话——代理重启后照样能取。
func (m *SessionManager) locateTranscriptImage(cwd, sid, alt, lineID string, n int) (locatedImage, string) {
	notFound := locatedImage{}
	keys := []string{sid}
	if alt != "" && alt != sid && validTranscriptKey(alt) {
		keys = append(keys, alt)
	}
	for i, key := range keys {
		img, code := m.locateInTranscript(cwd, key, lineID, n)
		if code == "" {
			return img, ""
		}
		if code == imageErrFileMissing && i < len(keys)-1 {
			continue // 文件不在：换兜底键再试一次
		}
		// 行/块不在或损坏：定位本身失效，换文件没有意义。
		return notFound, agentserver.ErrImageNotFoundAgent
	}
	return notFound, agentserver.ErrImageNotFoundAgent
}

// imageErrFileMissing / imageErrInvalidFrame 是代理侧的补充键：file_missing
// 是 locateInTranscript 的内部哨兵（文件级缺失，允许换兜底键重试，不外发）；
// invalid_frame 复用帧错误的封闭词汇（agentserver 未为它出常量）。
const (
	imageErrFileMissing  = "file_missing"
	imageErrInvalidFrame = "invalid_frame"
)

// locateInTranscript 在一份记录文件里定位目标行并解码第 n 个图片块：逐行
// 读（上限 72 MiB，超限行跳过——超上限的行装不下可取的原图）→ uuid 快速
// 预筛 → 解出 message.content → 枚举图片块取第 n 个 → 流式解码。
func (m *SessionManager) locateInTranscript(cwd, key, lineID string, n int) (locatedImage, string) {
	path := m.transcriptPath(cwd, key)
	file, err := os.Open(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			m.cfg.Log.Warn("image fetch could not open transcript", "path", path, "err", err)
		}
		return locatedImage{}, imageErrFileMissing
	}
	defer file.Close()
	lr := newLineReader(file, maxTranscriptLineBytes)
	needle := []byte(`"uuid":"` + lineID + `"`)
	for {
		line, info, err := lr.Next()
		if err != nil {
			if err == io.EOF {
				return locatedImage{}, agentserver.ErrImageNotFoundAgent
			}
			m.cfg.Log.Warn("image fetch transcript read failed", "path", path, "err", err)
			return locatedImage{}, agentserver.ErrImageNotFoundAgent
		}
		if info.TooLong || !bytes.Contains(line, needle) {
			continue // 超限行不可取（装不下原图）；预筛不命中零解析成本
		}
		var raw struct {
			UUID    string `json:"uuid"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal(line, &raw); err != nil || raw.UUID != lineID {
			continue // 预筛误命中（uuid 出现在别的字段值里）：不是目标行
		}
		imgs, _ := contentImages(raw.Message.Content)
		if n >= len(imgs) {
			return locatedImage{}, agentserver.ErrImageNotFoundAgent
		}
		return decodeTranscriptImage(imgs[n])
	}
}

// decodeTranscriptImage 把 base64 块流式解码成原字节并算 sha256（预览缓存
// 键）。base64 损坏按 image_not_found（数据与占位不再一致）。
func decodeTranscriptImage(b imageBlock) (locatedImage, string) {
	dec := base64.NewDecoder(base64.StdEncoding, strings.NewReader(b.Data))
	data, err := io.ReadAll(dec)
	if err != nil {
		return locatedImage{}, agentserver.ErrImageNotFoundAgent
	}
	sum := sha256.Sum256(data)
	mediaType := b.MediaType
	if mediaType == "" {
		mediaType = agentserver.ImageDefaultMediaType
	}
	return locatedImage{data: data, mediaType: mediaType, sha256: hex.EncodeToString(sum[:])}, ""
}
