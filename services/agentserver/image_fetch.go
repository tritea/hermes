// 取图编排（票 54，ADR-0015）：HTTP 取图请求经 WS 向在线代理下发
// image.fetch，把 image.chunk 逐块解码、边收边写、写后回 image.ack（窗口
// 流控）；超时/断开/协议错误发 image.cancel。服务器不整体缓冲——内存里
// 每请求至多 window × 2 MiB；图片字节不落盘、不缓存（ADR-0015）。
package agentserver

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/services"
)

// ImageStartFunc 是首块到达后的写头回调：传输层据此写响应头（媒体类型经
// 白名单清洗后使用，服务层只透传代理上报值）。只触发一次。
type ImageStartFunc func(mediaType string, totalBytes int)

// ImageStore 是占位消息的读取能力（接口定义在使用方），由
// repository/agentmessage.Store 实现。
type ImageStore interface {
	GetOwnedImageMessage(ctx context.Context, userID, sessionRowID, messageID string) (*model.AgentMessage, error)
}

// writeDeadlineSetter 是 sink 的可选写截止能力：真实 HTTP 响应写手（gin 的
// ResponseWriter）自带，测试写手按需实现。接口定义在使用方。
type writeDeadlineSetter interface {
	SetWriteDeadline(t time.Time) error
}

// 取图请求的运行时参数：先等名额最多 1 秒再回 429。
const imageSlotWait = time.Second

// 名额池的键类别。
const (
	imageLimitUser  = "user"
	imageLimitAgent = "agent"
)

// imageWaiter 是一次进行中的取图：数据块通道（容量 = window，投递方非阻
// 塞——慢网页不能堵住读循环与 permission.request 的排队）、终止错误通道
// 与下一个期望的块序号（仅投递方触碰）。
type imageWaiter struct {
	tokenID string
	chunks  chan Frame
	failed  chan error
	next    int
}

// fail 投递终止错误（幂等：已有终止错误时后来的被丢弃）。
func (w *imageWaiter) fail(err error) {
	select {
	case w.failed <- err:
	default:
	}
}

// imageLimits 是按用户与按代理的取图名额（计数信号量，容量 = 上限）。
type imageLimits struct {
	mu    sync.Mutex
	user  map[string]chan struct{}
	agent map[string]chan struct{}
}

func newImageLimits() *imageLimits {
	return &imageLimits{user: map[string]chan struct{}{}, agent: map[string]chan struct{}{}}
}

// semaphore 返回属主的名额池（不存在则按上限新建）。
func (l *imageLimits) semaphore(kind string, key string, limit int) chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	var pool map[string]chan struct{}
	if kind == imageLimitAgent {
		pool = l.agent
	} else {
		pool = l.user
	}
	if pool[key] == nil {
		pool[key] = semPoolOf(limit)
	}
	return pool[key]
}

// semPoolOf 建一个容量为 limit 的计数信号量池。
func semPoolOf(limit int) chan struct{} {
	if limit < 1 {
		limit = 1
	}
	return make(chan struct{}, limit)
}

// acquireImageSlot 先等最多 imageSlotWait 再放弃（plan §3.2：先等 1 秒再 429）。
func acquireImageSlot(pool chan struct{}) bool {
	timer := time.NewTimer(imageSlotWait)
	defer timer.Stop()
	select {
	case pool <- struct{}{}:
		return true
	case <-timer.C:
		return false
	}
}

// releaseImageSlot 释放一个名额（收到即归还）。
func releaseImageSlot(pool chan struct{}) {
	select {
	case <-pool:
	default:
	}
}

// imageChunkError 把 image.chunk 的终止错误键映射成 HTTP 错误（plan §3.3）。
func imageChunkError(key string) error {
	switch key {
	case ErrImageNotFoundAgent:
		return services.NewError(404, model.CodeNotFound, "这张图已不在电脑上")
	case ErrImageTooLargeAgent:
		return services.NewError(413, model.CodePayloadTooLarge, "原图超过上限，只提供预览")
	case AgentRejectFolderNotAllowed, AgentRejectAgentPaused, AgentRejectModeOff:
		return offlineErr()
	case ErrImageBusyAgent, AgentRejectRateLimited:
		return services.RateLimited(time.Second)
	case "invalid_frame", AgentRejectInternal:
		return internalErr()
	default:
		// 封闭词汇之外按内部错误处理（前端有兜底文案）。
		return internalErr()
	}
}

// FetchImage 取一张实时图片（票 54）：校验链（plan §3.3）→ 名额 → 下发
// image.fetch → 首块后写头 → 逐块解码写出、写后 ack → last 收尾。返回写
// 出的字节数；错误一律 *services.Error（或 ctx.Err()——网页断开）。
func (s *Service) FetchImage(ctx context.Context, userID, sessionRowID, messageID, variant string, sink io.Writer, onStart ImageStartFunc) (int64, error) {
	if !IsValidImageVariant(variant) {
		return 0, services.ValidationError([]model.FieldIssue{{Field: "variant", Rule: "oneof"}})
	}
	if s.images == nil || s.sessions == nil {
		return 0, internalErr()
	}
	row, ok, err := s.loadAgentSession(ctx, userID, sessionRowID)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, offlineErr()
	}
	msg, err := s.images.GetOwnedImageMessage(ctx, userID, sessionRowID, messageID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return 0, notFoundErr()
		}
		return 0, fmt.Errorf("failed to load image message: %w", err)
	}
	ph, err := ParseImagePlaceholder(string(msg.Text))
	if err != nil {
		// 占位解析失败（占位防线失效/历史坏行）：404 不泄露存在性，记日志。
		s.log.Warn("image placeholder failed to parse",
			"user_id", userID, "row_id", sessionRowID, "message_id", messageID, "err", err)
		return 0, notFoundErr()
	}
	if variant == ImageVariantOriginal && ph.Bytes > ImageOriginalMaxBytes {
		return 0, imageTooLargeErr()
	}
	if !s.registry.Online(row.APITokenID) {
		return 0, offlineErr()
	}
	userPool := s.imageLimits.semaphore(imageLimitUser, userID, ImageFetchPerUser)
	agentPool := s.imageLimits.semaphore(imageLimitAgent, row.APITokenID, ImageFetchPerAgent)
	// WHY 两段获取 + 显式归还：用户名额拿到后代理名额失败时，必须显式归还
	// 用户名额再返回——defer 还没注册，名额池随服务器终身存活，漏一次就
	// 永久少一个（审查 #2）。
	if !acquireImageSlot(userPool) {
		return 0, services.RateLimited(imageSlotWait)
	}
	if !acquireImageSlot(agentPool) {
		releaseImageSlot(userPool)
		return 0, services.RateLimited(imageSlotWait)
	}
	defer releaseImageSlot(userPool)
	defer releaseImageSlot(agentPool)

	fetchCtx, cancel := context.WithTimeout(ctx, s.imageMaxDuration)
	defer cancel()
	requestID := uuid.NewString()
	waiter := &imageWaiter{
		tokenID: row.APITokenID,
		chunks:  make(chan Frame, ImageFetchWindow),
		failed:  make(chan error, 1),
	}
	s.imageMu.Lock()
	s.pendingImages[requestID] = waiter
	s.imageMu.Unlock()
	// WHY defer 清理：失败路径（超时/断开/错误/离线）都走这里；成功收尾在
	// streamImageChunks 里先于末块 ack 注销（不给迟到块留窗口）。delete 幂等。
	defer s.clearPendingImage(requestID)

	fetchFrame := Frame{
		Type:               FrameImageFetch,
		RequestID:          requestID,
		SessionRowID:       row.ID,
		ClaudeSessionID:    ph.SID,
		AltClaudeSessionID: row.SessionKey,
		Cwd:                row.CWD,
		LineID:             ph.Line,
		ImageIndex:         ph.Index,
		SHA256:             ph.SHA256,
		Variant:            variant,
		Window:             ImageFetchWindow,
		ClientIP:           contextx.IP(ctx),
	}
	if !s.registry.Send(row.APITokenID, fetchFrame) {
		return 0, offlineErr()
	}

	return s.streamImageChunks(fetchCtx, waiter, requestID, row.APITokenID, sink, onStart)
}

// imageTooLargeErr 是原图超限的 413（不联络代理即可判，plan §3.3）。
func imageTooLargeErr() error {
	return services.NewError(413, model.CodePayloadTooLarge, "原图超过上限，只提供预览")
}

// streamImageChunks 是取图的流式循环：逐块解码写出、写后 ack、超时/断开/
// 协议错误的收尾（cancel + 等待表项由调用方 defer 清理）。
func (s *Service) streamImageChunks(
	ctx context.Context,
	waiter *imageWaiter,
	requestID string,
	tokenID string,
	sink io.Writer,
	onStart ImageStartFunc,
) (int64, error) {
	var written int64
	started := false
	next := 0
	for {
		wait := s.imageChunkIdleTimeout
		if !started {
			wait = s.imageFirstChunkTimeout
		}
		timer := time.NewTimer(wait)
		select {
		case f := <-waiter.chunks:
			timer.Stop()
			if f.Error != "" {
				return written, imageChunkError(f.Error)
			}
			if f.Index != next {
				s.log.Warn("image chunk index out of order",
					"request_id", requestID, "index", f.Index, "expected", next)
				return written, internalErr()
			}
			data, err := base64.StdEncoding.DecodeString(f.Data)
			if err != nil {
				s.log.Warn("image chunk base64 decode failed", "request_id", requestID, "err", err)
				return written, internalErr()
			}
			if !started {
				if onStart != nil {
					onStart(f.MediaType, f.TotalBytes)
				}
				started = true
			}
			// 写截止（审查 #3）：每块写出前给 sink 设截止——停止读取的网页
			// 客户端（连接不断）会在 Write 里阻塞，没有截止就把 handler 连同
			// 两个名额与等待表项占住几分钟。sink 不支持时尽力而为（无截止）。
			if ds, ok := sink.(writeDeadlineSetter); ok {
				_ = ds.SetWriteDeadline(time.Now().Add(s.imageChunkWriteTimeout))
			}
			n, err := sink.Write(data)
			if err != nil {
				// 写失败多半是客户端断了（TCP 写错误而非 ctx）：发 cancel，
				// 别让代理干等 ack 空闲超时（审查 #4）。
				s.sendImageCancel(tokenID, requestID)
				return written, fmt.Errorf("failed to write image chunk: %w", err)
			}
			written += int64(n)
			if f.Last {
				// 先注销等待表项再回 ack：取图已结束，此后迟到的重复块/
				// 窗口外块必然查无此 request_id，按未知静默丢弃（记 Debug、
				// 不产生任何回应帧）——不留“表项还在、无人消费”的窗口。
				s.clearPendingImage(requestID)
				if !s.registry.Send(tokenID, Frame{
					Type: FrameImageAck, RequestID: requestID, Index: f.Index,
				}) {
					return written, offlineErr()
				}
				return written, nil
			}
			if !s.registry.Send(tokenID, Frame{
				Type: FrameImageAck, RequestID: requestID, Index: f.Index,
			}) {
				return written, offlineErr()
			}
			next++
		case err := <-waiter.failed:
			timer.Stop()
			return written, err
		case <-timer.C:
			s.sendImageCancel(tokenID, requestID)
			return written, imageGatewayTimeoutErr()
		case <-ctx.Done():
			timer.Stop()
			s.sendImageCancel(tokenID, requestID)
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return written, imageGatewayTimeoutErr()
			}
			return written, ctx.Err()
		}
	}
}

// imageGatewayTimeoutErr 是等代理块的 504（与 resumable 超时同一文案）。
func imageGatewayTimeoutErr() error {
	return services.NewError(504, model.CodeAgentOffline, "代理未响应")
}

// sendImageCancel 尽力而为发 image.cancel（离线时 Registry.Send 返回 false，
// 代理侧还有“等 ack 空闲超时”自行中止兜底）。
func (s *Service) sendImageCancel(tokenID, requestID string) {
	if !s.registry.Send(tokenID, Frame{Type: FrameImageCancel, RequestID: requestID}) {
		s.log.Debug("image.cancel not delivered (agent offline)", "request_id", requestID)
	}
}

// handleImageChunk 处理 image.chunk（挂进 dispatch）：与其余入站帧同一严格
// seq 门；request_id 空 → invalid_frame；投递给等待中的取图请求，未知/
// 已结束的 request_id 记日志丢弃（水位照常推进）。
func (s *Service) handleImageChunk(tok model.APIToken, frame Frame, watermark *int64) *Frame {
	if frame.Seq != *watermark+1 {
		return nil // WHY：重复/乱序/跳号按幂等丢弃（ADR-0013、spec 5）
	}
	if frame.RequestID == "" {
		return s.invalidFrame(frame)
	}
	*watermark = frame.Seq
	// 迟到/未知 request_id 静默丢弃（plan §3.2，ticket 54 审查后的既定行为）：
	// 不记每次成功后的收尾日志，只在这里留一条 Warn 给真正的窗口外乱发。
	s.deliverImageChunk(tok.ID, frame)
	return nil
}

// deliverImageChunk 把一块投递给等待方：error 非空即终止失败；Token 不匹配
// （他人连接冒认 request_id）或 index 不连续、超出投递窗口按协议错误终止。
// 返回 false 表示 request_id 未知（已结束/已清理）——静默丢弃。
func (s *Service) deliverImageChunk(tokenID string, frame Frame) bool {
	s.imageMu.Lock()
	waiter, ok := s.pendingImages[frame.RequestID]
	s.imageMu.Unlock()
	if !ok {
		return false
	}
	if waiter.tokenID != tokenID {
		// 纵深防御：request_id 是服务器生成的一次性关联键，正常不会跨连接；
		// 不匹配按丢弃处理并记 Warn（不失败等待方——那会给冒认者反馈信道）。
		s.log.Warn("image chunk token mismatch dropped",
			"request_id", frame.RequestID, "expected_token", waiter.tokenID, "got_token", tokenID)
		return true
	}
	if frame.Error != "" {
		waiter.fail(imageChunkError(frame.Error))
		return true
	}
	if frame.Index != waiter.next {
		s.log.Warn("image chunk index out of order",
			"request_id", frame.RequestID, "index", frame.Index, "expected", waiter.next)
		waiter.fail(internalErr())
		return true
	}
	waiter.next++
	// 非阻塞投递（容量 = window）：放不下说明代理在窗口外乱发——协议错误，
	// 慢网页客户端不能因此堵住读循环。
	select {
	case waiter.chunks <- frame:
	default:
		s.log.Warn("image chunk exceeded delivery window",
			"request_id", frame.RequestID, "index", frame.Index)
		waiter.fail(internalErr())
	}
	return true
}

// clearPendingImage 删除等待表项（幂等）。
func (s *Service) clearPendingImage(requestID string) {
	s.imageMu.Lock()
	delete(s.pendingImages, requestID)
	s.imageMu.Unlock()
}

// failPendingImages 在代理下线时失败该 Token 名下全部未结束的取图请求
// （409 agent_offline）：等待表项清理，不等超时。表项删除与失败投递都在
// 锁内完成：投递方（读循环）随后要么查无此 request_id、要么与这里的删除
// 竞争——两条路都不产生回应帧。
func (s *Service) failPendingImages(tokenID string) {
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	for id, w := range s.pendingImages {
		if w.tokenID == tokenID {
			w.fail(offlineErr())
			delete(s.pendingImages, id)
		}
	}
}
