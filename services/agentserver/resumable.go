// 可续开列表的查询协议（票 05b，spec 3 决策 8/ADR-0014）：HTTP 请求经 WS
// 向代理发起 resumable.query，在连接上按 request_id 等待 resumable.report。
// 代理只回报本地 transcript 的只读元数据；interactive 由服务器按“是否存在
// purpose=agent Token 名下的同键会话行”计算，不采信代理上报。
package agentserver

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// ResumableResult 是可续开列表的一行（HTTP 回应）：interactive=true 表示
// 终端交互会话，续开必须 --fork-session（ADR-0014）。Folder 是该 transcript
// 所在编码目录对应的本地子目录（票 13）：子树扫描后每条有自己的归属目录，
// 前端按它分组。
type ResumableResult struct {
	SessionID   string
	DisplayName string
	Summary     string
	CreatedAt   string
	Interactive bool
	Folder      string
}

// resumablePage 是一次可续开报告的内容（票 43）：这一页的条目与扫描总数。
type resumablePage struct {
	items []ResumableSession
	total int
}

// ResumableSessions 向在线代理查询某白名单目录下的本地 transcripts（票 05b）：
// 校验归于属主、在线与目录白名单后，经注册表下发 resumable.query，在 HTTP
// 请求内等待报告（上限 resumableTimeout）。等待表项在超时、客户端断开与
// 投递三条路径都会清理，不给 map 留泄漏。票 43：offset/limit 分页与
// subtree=false 的精确目录模式随查询下发；返回这一页与扫描总数（旧代理不
// 带 total 时总数取本页条数）。
func (s *Service) ResumableSessions(ctx context.Context, userID, agentID, folder string, offset, limit int, subtree bool) ([]ResumableResult, int, error) {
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
	// 子树语义（票 12，决策 17）：目录在任一上报根的子树内即可查——可续开
	// 扫描按所选目录自己的编码目录进行（每个 cwd 有自己的 transcripts）。
	if !UnderWhitelist(folder, ann.Folders) {
		return nil, 0, folderNotAllowedErr()
	}
	if s.sessionAdmin == nil {
		return nil, 0, internalErr()
	}

	requestID := uuid.NewString()
	// 缓冲 1：投递方永不被阻塞；等待方超时后迟到投递也不会卡住。
	wait := make(chan resumablePage, 1)
	s.resumableMu.Lock()
	s.pendingResumable[requestID] = wait
	s.resumableMu.Unlock()
	// WHY defer 清理：超时、ctx 取消与投递后的正常返回都走这里；投递路径
	// 也先删表项再投递，delete 幂等。
	defer s.clearPendingResumable(requestID)

	if !s.registry.Send(tok.ID, Frame{
		Type:      FrameResumableQuery,
		RequestID: requestID,
		Folder:    folder,
		Offset:    offset,
		Limit:     limit,
		Subtree:   &subtree,
	}) {
		return nil, 0, offlineErr()
	}

	timer := time.NewTimer(s.resumableTimeout)
	defer timer.Stop()
	select {
	case page := <-wait:
		owned, err := s.sessionAdmin.AgentSessionKeysOwned(ctx, userID, sessionIDsOf(page.items))
		if err != nil {
			return nil, 0, fmt.Errorf("failed to resolve interactive sessions: %w", err)
		}
		results := annotateInteractive(page.items, owned)
		// 票 47（spec 决策 53）：代理扫描的是目录下全部 *.jsonl，其中包含
		// 终端里跑的 Claude Code（hook 上报）写下的 transcript——它们归本机
		// 对话页签，不能混进“聊天”候选（点开也没有可用的会话行）。这里按
		// hook 用途的会话行剔除。
		hookOwned, err := s.sessionAdmin.HookSessionKeysOwned(ctx, userID, sessionIDsOf(page.items))
		if err != nil {
			return nil, 0, fmt.Errorf("failed to resolve hook sessions: %w", err)
		}
		kept := dropHookOwned(results, hookOwned)
		// total 是“扫描总数”的快照（代理先分页、服务端后过滤）：只能按本页
		// 实际剔除的条数下调，前面页已滤掉的不在快照里。best-effort——客户端
		// 继续翻页即可拿到完整结果，不会因此丢条目。
		total := page.total - (len(results) - len(kept))
		if total < 0 {
			total = 0
		}
		return kept, total, nil
	case <-timer.C:
		// 504：网关等待上游（代理）超时的语义，错误码沿用 agent_offline。
		return nil, 0, services.NewError(504, model.CodeAgentOffline, "代理未响应")
	case <-ctx.Done():
		// 客户端断开：不写回应（handler 直接返回），表项由 defer 清理。
		return nil, 0, ctx.Err()
	}
}

// handleResumableReport 处理 resumable.report：与既有帧一致的 seq 幂等，
// request_id 对不上（迟到/未知）只记日志丢弃——但 seq 已合法，水位照常
// 推进，否则后续帧会被永久卡住。报告不按 Token 限定作用域：request_id 是
// 服务器生成的一次性关联键，不构成探测通道。
func (s *Service) handleResumableReport(tok model.APIToken, frame Frame, watermark *int64) *Frame {
	if frame.Seq != *watermark+1 {
		return nil // WHY：重复/乱序/跳号按幂等丢弃（ADR-0013、spec 5）
	}
	if frame.RequestID == "" {
		return s.invalidFrame(frame)
	}
	*watermark = frame.Seq
	if !s.deliverResumable(frame.RequestID, frame.Resumables, frame.Total) {
		s.log.Warn("resumable report for unknown request dropped",
			"token_id", tok.ID, "request_id", frame.RequestID)
	}
	return nil
}

// deliverResumable 把报告投递给等待方并删除表项；未知 request_id 返回 false。
// 缓冲通道只有 1，等待方已超时也不会阻塞投递（值随通道被回收）。票 43：
// 旧代理不带 total（零值）时总数取本页条数。
func (s *Service) deliverResumable(requestID string, list []ResumableSession, total int) bool {
	s.resumableMu.Lock()
	wait, ok := s.pendingResumable[requestID]
	if ok {
		delete(s.pendingResumable, requestID)
	}
	s.resumableMu.Unlock()
	if !ok {
		return false
	}
	// 复制一份：帧解码后的切片归读循环所有，不把可变别名交给等待方。
	owned := append([]ResumableSession(nil), list...)
	if total <= 0 {
		total = len(owned)
	}
	select {
	case wait <- resumablePage{items: owned, total: total}:
	default:
	}
	return true
}

// clearPendingResumable 删除等待表项（幂等）。
func (s *Service) clearPendingResumable(requestID string) {
	s.resumableMu.Lock()
	delete(s.pendingResumable, requestID)
	s.resumableMu.Unlock()
}

// annotateInteractive 是纯函数：按服务端反查到的代理托管会话键集合给每条
// 可续开条目标注 interactive（存在代理托管行 → false，否则 true）。不采信
// 代理上报（代理不知道服务器侧的行归属）。
func annotateInteractive(list []ResumableSession, owned map[string]bool) []ResumableResult {
	out := make([]ResumableResult, 0, len(list))
	for _, item := range list {
		out = append(out, ResumableResult{
			SessionID:   item.SessionID,
			DisplayName: item.DisplayName,
			Summary:     item.Summary,
			CreatedAt:   item.CreatedAt,
			Interactive: !owned[item.SessionID],
			Folder:      item.Folder,
		})
	}
	return out
}

// dropHookOwned 剔除属于 hook 会话的行（票 47）：它们归本机对话页签，
// 不是远程对话。保持其余条目的原顺序。
func dropHookOwned(list []ResumableResult, hookOwned map[string]bool) []ResumableResult {
	if len(hookOwned) == 0 {
		return list
	}
	kept := make([]ResumableResult, 0, len(list))
	for _, item := range list {
		if hookOwned[item.SessionID] {
			continue
		}
		kept = append(kept, item)
	}
	return kept
}

// sessionIDsOf 取报告里的会话键（去重交给批量查询的 IN，重复项无害）。
func sessionIDsOf(list []ResumableSession) []string {
	ids := make([]string, 0, len(list))
	for _, item := range list {
		if item.SessionID != "" {
			ids = append(ids, item.SessionID)
		}
	}
	return ids
}
