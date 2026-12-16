// 白名单根下子目录的查询协议（票 12，spec 增补 III 决策 17）：HTTP 请求经
// WS 向代理发起 dir.list，在连接上按 request_id 等待 dir.report。代理只
// 列举本地白名单根的直属子目录（一层；更深层次由前端逐层展开再查），web
// 的新建表单用它做“根目录 → 子目录”两级选择。校验链与可续开查询完全
// 一致（归属/在线/白名单根），超时口径也一致（504 + 等待表清理防泄漏）。
package agentserver

import (
	"context"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// AgentDirs 向在线代理查询某白名单根的直属子目录（票 12）：校验链与可续
// 开查询完全一致（归属/在线），目录必须是上报根之一——根判定用子树语义
// 的上界（票 12）：列举的语义就是“根下第一层”，不做子树展开校验。
// dirsPage 是一次子目录报告的内容（票 43）：这一页与全部直属子目录数。
type dirsPage struct {
	items []DirEntry
	total int
}

func (s *Service) AgentDirs(ctx context.Context, userID, agentID, folder string, offset, limit int) ([]DirEntry, int, error) {
	tok, err := s.agentToken(ctx, userID, agentID)
	if err != nil {
		return nil, 0, err
	}
	if !s.registry.Online(tok.ID) {
		return nil, 0, offlineErr()
	}
	ann, err := s.whitelistOf(tok.ID)
	if err != nil {
		return nil, 0, err
	}
	if !isAnnouncedRoot(folder, ann.Folders) {
		return nil, 0, folderNotAllowedErr()
	}

	requestID := uuid.NewString()
	// 缓冲 1：投递方永不被阻塞；等待方超时后迟到投递也不会卡住（与可续开
	// 查询的等待表同一手法）。
	wait := make(chan dirsPage, 1)
	s.dirMu.Lock()
	s.pendingDirs[requestID] = wait
	s.dirMu.Unlock()
	// WHY defer 清理：超时、ctx 取消与投递后的正常返回都走这里；投递路径
	// 也先删表项再投递，delete 幂等。
	defer s.clearPendingDir(requestID)

	if !s.registry.Send(tok.ID, Frame{
		Type:      FrameDirList,
		RequestID: requestID,
		Folder:    folder,
		Offset:    offset,
		Limit:     limit,
	}) {
		return nil, 0, offlineErr()
	}

	// 与可续开查询同一等待上限（10 秒，可配置）：列举一个目录是本地磁盘
	// 操作，超时口径保持一致，前端不用记两套预期。
	timer := time.NewTimer(s.resumableTimeout)
	defer timer.Stop()
	select {
	case page := <-wait:
		return page.items, page.total, nil
	case <-timer.C:
		// 504：网关等待上游（代理）超时的语义，错误码沿用 agent_offline。
		return nil, 0, services.NewError(504, model.CodeAgentOffline, "代理未响应")
	case <-ctx.Done():
		// 客户端断开：不写回应（handler 直接返回），表项由 defer 清理。
		return nil, 0, ctx.Err()
	}
}

// handleDirReport 处理 dir.report：与既有帧一致的 seq 幂等，request_id 对
// 不上（迟到/未知）只记日志丢弃——但 seq 已合法，水位照常推进，否则后续
// 帧会被永久卡住。报告不按 Token 限定作用域：request_id 是服务器生成的一
// 次性关联键，不构成探测通道。
func (s *Service) handleDirReport(tok model.APIToken, frame Frame, watermark *int64) *Frame {
	if frame.Seq != *watermark+1 {
		return nil // WHY：重复/乱序/跳号按幂等丢弃（ADR-0013、spec 5）
	}
	if frame.RequestID == "" {
		return s.invalidFrame(frame)
	}
	*watermark = frame.Seq
	if !s.deliverDirs(frame.RequestID, frame.Dirs, frame.Total) {
		s.log.Warn("dir report for unknown request dropped",
			"token_id", tok.ID, "request_id", frame.RequestID)
	}
	return nil
}

// deliverDirs 把报告投递给等待方并删除表项；未知 request_id 返回 false。
// 缓冲通道只有 1，等待方已超时也不会阻塞投递（值随通道被回收）。复制一
// 份：帧解码后的切片归读循环所有，不把可变别名交给等待方（不可变原则）。
// 票 43：旧代理不带 total（零值）时总数取本页条数。
func (s *Service) deliverDirs(requestID string, dirs []DirEntry, total int) bool {
	s.dirMu.Lock()
	wait, ok := s.pendingDirs[requestID]
	if ok {
		delete(s.pendingDirs, requestID)
	}
	s.dirMu.Unlock()
	if !ok {
		return false
	}
	owned := append([]DirEntry(nil), dirs...)
	if total <= 0 {
		total = len(owned)
	}
	select {
	case wait <- dirsPage{items: owned, total: total}:
	default:
	}
	return true
}

// clearPendingDir 删除等待表项（幂等）。
func (s *Service) clearPendingDir(requestID string) {
	s.dirMu.Lock()
	delete(s.pendingDirs, requestID)
	s.dirMu.Unlock()
}

// isAnnouncedRoot 报告 folder 是否恰好是上报白名单根之一（票 12 的根判定
// 上界）：子目录列举只对根做（根下第一层），不做子树展开校验；判定沿用
// SameDir 的平台语义（Windows 大小写不敏感）。
func isAnnouncedRoot(folder string, folders []string) bool {
	for _, f := range folders {
		if SameDir(folder, f) {
			return true
		}
	}
	return false
}
