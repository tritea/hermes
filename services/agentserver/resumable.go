// 可续开列表的查询协议（票 05b，spec 3 决策 8/ADR-0014）：HTTP 请求经 WS
// 向代理发起 resumable.query，在连接上按 request_id 等待 resumable.report。
// 代理只回报本地 transcript 的只读元数据；interactive 由服务器按“是否存在
// purpose=agent Token 名下的同键会话行”计算，不采信代理上报。票 68：不再
// 剔除 hook 用途有行的键，改为每条标注它属于哪条对话（conversation_id）；
// 成功扫描写内存快照，代理离线时回最后一次快照并标 stale。
package agentserver

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// ResumableResult 是可续开列表的一行（HTTP 回应）：interactive=true 表示
// 终端交互会话，续开必须 --fork-session（ADR-0014）。Folder 是该 transcript
// 所在编码目录对应的本地子目录（票 13）：子树扫描后每条有自己的归属目录，
// 前端按它分组。票 68：ConversationID 是该会话键在本助手下对应对话的规范
// 行 ID（没有对话为空串，即“只在电脑上”）；Stale/ScannedAt 是分页回应的
// 扫描元数据（在线 stale=false；离线快照 stale=true 且 ScannedAt 是那次
// 扫描时刻）。
type ResumableResult struct {
	SessionID      string
	DisplayName    string
	Summary        string
	CreatedAt      string
	Interactive    bool
	Folder         string
	ConversationID string
	Stale          bool
	ScannedAt      string
}

// ResumableOutcome 是一次可续开查询的完整结果（含分页回应需要的元数据）。
type ResumableOutcome struct {
	Items     []ResumableResult
	Total     int
	Stale     bool
	ScannedAt time.Time
}

// resumablePage 是一次可续开报告的内容（票 43）：这一页的条目与扫描总数。
type resumablePage struct {
	items []ResumableSession
	total int
}

// resumableSnapshot 是一次成功扫描的原始报告（票 68）：按
// tokenID|folder|subtree|offset|limit 保留最近 20 页，重启即清。
type resumableSnapshot struct {
	items     []ResumableSession
	total     int
	scannedAt time.Time
}

// resumableSnapshotMax 是内存里保留的可续开快照页数上限（票 68 §2.2）。
const resumableSnapshotMax = 20

// ResumableSessions 向在线代理查询某白名单目录下的本地 transcripts（票 05b）：
// 校验归于属主、在线与目录白名单后，经注册表下发 resumable.query，在 HTTP
// 请求内等待报告（上限 resumableTimeout）。等待表项在超时、客户端断开与
// 投递三条路径都会清理，不给 map 留泄漏。票 43：offset/limit 分页与
// subtree=false 的精确目录模式随查询下发；返回这一页与扫描总数（旧代理不
// 带 total 时总数取本页条数）。票 68：保留原返回形状，元数据用
// ResumableSessionsWithMeta。
func (s *Service) ResumableSessions(ctx context.Context, userID, agentID, folder string, offset, limit int, subtree bool) ([]ResumableResult, int, error) {
	out, err := s.ResumableSessionsWithMeta(ctx, userID, agentID, folder, offset, limit, subtree)
	if err != nil {
		return nil, 0, err
	}
	return out.Items, out.Total, nil
}

// ResumableSessionsWithMeta 同 ResumableSessions，另返回 stale 与扫描时刻
// （票 68 §2.2）：代理离线时有（助手、目录、subtree、offset、limit）完全
// 一致的最后一次成功扫描快照就回 200、stale=true、scanned_at 是那次时刻；
// 没有快照（参数不同也算没有）仍回 409。
func (s *Service) ResumableSessionsWithMeta(ctx context.Context, userID, agentID, folder string, offset, limit int, subtree bool) (ResumableOutcome, error) {
	var out ResumableOutcome
	tok, err := s.agentToken(ctx, userID, agentID)
	if err != nil {
		return out, err
	}
	if !s.registry.Online(tok.ID) {
		// 票 68 审查第 7 条：离线回放前用最后上报的白名单再确认目录仍在
		// 允许范围里；不在（或从未上报）按无快照 409。
		ann, ok := s.LastAnnounced(tok.ID)
		if !ok || !UnderWhitelist(folder, ann.Folders) {
			return out, offlineErr()
		}
		snap, ok := s.loadResumableSnapshot(tok.ID, folder, subtree, offset, limit)
		if !ok {
			return out, offlineErr()
		}
		if s.sessionAdmin == nil {
			return out, internalErr()
		}
		items, err := s.annotateResumable(ctx, userID, tok.ID, snap.items)
		if err != nil {
			return out, err
		}
		return finishResumableOutcome(items, snap.total, true, snap.scannedAt), nil
	}
	ann, err := s.whitelistOf(tok.ID)
	if err != nil {
		return out, err
	}
	// 子树语义（票 12，决策 17）：目录在任一上报根的子树内即可查——可续开
	// 扫描按所选目录自己的编码目录进行（每个 cwd 有自己的 transcripts）。
	if !UnderWhitelist(folder, ann.Folders) {
		return out, folderNotAllowedErr()
	}
	if s.sessionAdmin == nil {
		return out, internalErr()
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
		return out, offlineErr()
	}

	timer := time.NewTimer(s.resumableTimeout)
	defer timer.Stop()
	select {
	case page := <-wait:
		scannedAt := s.clock.Now()
		// 票 68：成功扫描写快照（按 tokenID|folder|subtree|offset|limit，
		// 保留最近 20 页）。
		s.saveResumableSnapshot(tok.ID, folder, subtree, offset, limit, page.items, page.total, scannedAt)
		items, err := s.annotateResumable(ctx, userID, tok.ID, page.items)
		if err != nil {
			return out, err
		}
		// 票 68：不再剔除 hook 用途有行的键，total 也不再下调。
		return finishResumableOutcome(items, page.total, false, scannedAt), nil
	case <-timer.C:
		// 504：网关等待上游（代理）超时的语义，错误码沿用 agent_offline。
		return out, services.NewError(504, model.CodeAgentOffline, "代理未响应")
	case <-ctx.Done():
		// 客户端断开：不写回应（handler 直接返回），表项由 defer 清理。
		return out, ctx.Err()
	}
}

// annotateResumable 给一页原始扫描条目补 interactive（服务端按代理托管行
// 反查）与 conversation_id（对话规范行 ID，没有为空串）。
func (s *Service) annotateResumable(ctx context.Context, userID, tokenID string, raw []ResumableSession) ([]ResumableResult, error) {
	owned, err := s.sessionAdmin.AgentSessionKeysOwned(ctx, userID, sessionIDsOf(raw))
	if err != nil {
		return nil, fmt.Errorf("failed to resolve interactive sessions: %w", err)
	}
	results := annotateInteractive(raw, owned)
	convIDs := s.resolveConversationIDs(ctx, userID, tokenID, sessionIDsOf(raw))
	return annotateConversationID(results, convIDs), nil
}

// finishResumableOutcome 给每条结果盖 stale/scanned_at（RFC3339，UTC）并
// 组装完整结果。
func finishResumableOutcome(items []ResumableResult, total int, stale bool, scannedAt time.Time) ResumableOutcome {
	stamp := scannedAt.UTC().Format(time.RFC3339)
	for i := range items {
		items[i].Stale = stale
		items[i].ScannedAt = stamp
	}
	return ResumableOutcome{Items: items, Total: total, Stale: stale, ScannedAt: scannedAt}
}

// saveResumableSnapshot 写入一次成功扫描的原始报告快照（票 68）：按
// tokenID|folder|subtree|offset|limit 键覆盖，保留最近 20 页（超出淘汰最旧）。
func (s *Service) saveResumableSnapshot(tokenID, folder string, subtree bool, offset, limit int, items []ResumableSession, total int, at time.Time) {
	key := resumableSnapshotKey(tokenID, folder, subtree, offset, limit)
	copied := append([]ResumableSession(nil), items...)
	s.resumableSnapshotMu.Lock()
	defer s.resumableSnapshotMu.Unlock()
	if s.resumableSnapshots == nil {
		s.resumableSnapshots = map[string]resumableSnapshot{}
	}
	s.resumableSnapshots[key] = resumableSnapshot{items: copied, total: total, scannedAt: at}
	// 刷新最近使用顺序：先移除既有键再追加到队尾。
	order := make([]string, 0, len(s.resumableSnapshotOrder)+1)
	for _, k := range s.resumableSnapshotOrder {
		if k != key {
			order = append(order, k)
		}
	}
	order = append(order, key)
	for len(order) > resumableSnapshotMax {
		delete(s.resumableSnapshots, order[0])
		order = order[1:]
	}
	s.resumableSnapshotOrder = order
}

// loadResumableSnapshot 取一次成功扫描的快照副本（票 68）：只有
// folder/subtree/offset/limit 完全一致才命中。没有返回 false。
func (s *Service) loadResumableSnapshot(tokenID, folder string, subtree bool, offset, limit int) (resumableSnapshot, bool) {
	key := resumableSnapshotKey(tokenID, folder, subtree, offset, limit)
	s.resumableSnapshotMu.Lock()
	defer s.resumableSnapshotMu.Unlock()
	snap, ok := s.resumableSnapshots[key]
	if !ok {
		return resumableSnapshot{}, false
	}
	out := resumableSnapshot{
		items:     append([]ResumableSession(nil), snap.items...),
		total:     snap.total,
		scannedAt: snap.scannedAt,
	}
	return out, true
}

// DropResumableSnapshots 清除某令牌的全部可续开扫描快照（票 68 审查第 7 条：
// 撤销接入码时调用，避免被撤销的令牌继续在内存里留存扫描结果）。
func (s *Service) DropResumableSnapshots(tokenID string) {
	prefix := tokenID + "|"
	s.resumableSnapshotMu.Lock()
	defer s.resumableSnapshotMu.Unlock()
	kept := s.resumableSnapshotOrder[:0]
	for _, k := range s.resumableSnapshotOrder {
		if strings.HasPrefix(k, prefix) {
			delete(s.resumableSnapshots, k)
			continue
		}
		kept = append(kept, k)
	}
	s.resumableSnapshotOrder = kept
}

// resumableSnapshotKey 是快照键：tokenID|folder|subtree|offset|limit
// （票 68 §2.2，审查第 2 条：离线回放只认参数完全一致的那一页）。
func resumableSnapshotKey(tokenID, folder string, subtree bool, offset, limit int) string {
	return tokenID + "|" + folder + "|" + strconv.FormatBool(subtree) +
		"|" + strconv.Itoa(offset) + "|" + strconv.Itoa(limit)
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

// annotateConversationID 是纯函数：给每条可续开条目填该会话键对应的对话
// 规范行 ID（票 68）；没有对应对话的条目保持空串（只在电脑上）。保持原
// 顺序，不剔除任何条目。
func annotateConversationID(list []ResumableResult, convIDs map[string]string) []ResumableResult {
	out := make([]ResumableResult, len(list))
	for i := range list {
		out[i] = list[i]
		out[i].ConversationID = convIDs[list[i].SessionID]
	}
	return out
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
