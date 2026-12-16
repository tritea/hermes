// 目录索引的查询协议（票 43 增补）：HTTP 请求经 WS 向代理发起 folders.query，
// 在连接上按 request_id 等待 folders.report。代理只回报“哪些目录有本地会话、
// 各有多少”（只数 *.jsonl 文件名，从不读内容）；校验链与可续开/子目录查询
// 一致：归属 404、离线 409 agent_offline，等待超时 504。
package agentserver

import (
	"context"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// AgentFolders 向在线代理查询本地目录索引（票 43 增补）：与可续开/子目录
// 查询同一校验链与等待表模式（超时、客户端断开与投递三条路径都清表项）。
func (s *Service) AgentFolders(ctx context.Context, userID, agentID string) ([]FolderInfo, error) {
	tok, err := s.agentToken(ctx, userID, agentID)
	if err != nil {
		return nil, err
	}
	if !s.registry.Online(tok.ID) {
		return nil, offlineErr()
	}

	requestID := uuid.NewString()
	// 缓冲 1：投递方永不被阻塞；等待方超时后迟到投递也不会卡住。
	wait := make(chan []FolderInfo, 1)
	s.folderMu.Lock()
	s.pendingFolders[requestID] = wait
	s.folderMu.Unlock()
	// WHY defer 清理：超时、ctx 取消与投递后的正常返回都走这里；投递路径
	// 也先删表项再投递，delete 幂等。
	defer s.clearPendingFolders(requestID)

	if !s.registry.Send(tok.ID, Frame{
		Type:      FrameFoldersQuery,
		RequestID: requestID,
	}) {
		return nil, offlineErr()
	}

	// 与可续开/子目录查询同一等待上限：目录索引是本地磁盘列举，口径一致。
	timer := time.NewTimer(s.resumableTimeout)
	defer timer.Stop()
	select {
	case infos := <-wait:
		return infos, nil
	case <-timer.C:
		// 504：网关等待上游（代理）超时的语义，错误码沿用 agent_offline。
		return nil, services.NewError(504, model.CodeAgentOffline, "代理未响应")
	case <-ctx.Done():
		// 客户端断开：不写回应（handler 直接返回），表项由 defer 清理。
		return nil, ctx.Err()
	}
}

// handleFoldersReport 处理 folders.report：与其余报告同一 seq 幂等与
// request_id 关联规则（迟到/未知只记日志丢弃，水位照常推进）。
func (s *Service) handleFoldersReport(tok model.APIToken, frame Frame, watermark *int64) *Frame {
	if frame.Seq != *watermark+1 {
		return nil // WHY：重复/乱序/跳号按幂等丢弃（ADR-0013、spec 5）
	}
	if frame.RequestID == "" {
		return s.invalidFrame(frame)
	}
	*watermark = frame.Seq
	if !s.deliverFolders(frame.RequestID, frame.FolderInfos) {
		s.log.Warn("folders report for unknown request dropped",
			"token_id", tok.ID, "request_id", frame.RequestID)
	}
	return nil
}

// deliverFolders 把目录索引投递给等待方并删除表项；未知 request_id 返回
// false。复制一份：帧解码后的切片归读循环所有（不可变原则）。
func (s *Service) deliverFolders(requestID string, infos []FolderInfo) bool {
	s.folderMu.Lock()
	wait, ok := s.pendingFolders[requestID]
	if ok {
		delete(s.pendingFolders, requestID)
	}
	s.folderMu.Unlock()
	if !ok {
		return false
	}
	owned := append([]FolderInfo(nil), infos...)
	select {
	case wait <- owned:
	default:
	}
	return true
}

// clearPendingFolders 删除等待表项（幂等）。
func (s *Service) clearPendingFolders(requestID string) {
	s.folderMu.Lock()
	delete(s.pendingFolders, requestID)
	s.folderMu.Unlock()
}
