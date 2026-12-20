// follow.go 是跟随（票 64，spec 决策 71）的服务器侧：代理 WS 认证通过后，
// 为该接入码名下 cwd 非空的每个对话行各发一帧 session.follow（不分状态、
// 不筛来源）。行清单两条查询（行列表 + 消息存在性聚合）；依赖缺省（最小
// 装配）或查询失败就不发、记日志，下次重连再发。帧由写协程直写、排在
// auth_ok 之后（connection.go）——不走会丢帧的深 64 出站队列。
package agentserver

import (
	"context"

	"git.podcode.net/podcode/hermes/model"
)

// followFrames 组一条连接认证后要直写的 session.follow 帧序列：范围为
// api_token_id 等于本接入码且 cwd 非空的全部行，按
// created_at 升序，一行一帧；import_history = 行上没有任何 agent_messages
// （false 时键经 omitempty 不出现在线上形态，代理按缺省 false 处理）。
func (s *Service) followFrames(ctx context.Context, tok model.APIToken) []Frame {
	if s.sessionAdmin == nil || s.store == nil {
		return nil // 依赖缺省（最小装配）：不发，下次重连再发
	}
	rows, err := s.sessionAdmin.ListAgentSessionRowsByToken(ctx, tok.ID)
	if err != nil {
		s.log.Warn("failed to list agent session rows for follow",
			"token_id", tok.ID, "err", err)
		return nil
	}
	if len(rows) == 0 {
		return nil
	}
	sids := make([]string, 0, len(rows))
	for i := range rows {
		sids = append(sids, rows[i].ID)
	}
	presence, err := s.store.MessagePresence(ctx, tok.UserID, sids)
	if err != nil {
		s.log.Warn("failed to check message presence for follow",
			"token_id", tok.ID, "err", err)
		return nil
	}
	frames := make([]Frame, 0, len(rows))
	for i := range rows {
		row := rows[i]
		frames = append(frames, Frame{
			Type:            FrameSessionFollow,
			SessionRowID:    row.ID,
			ClaudeSessionID: row.SessionKey,
			Cwd:             row.CWD,
			ImportHistory:   !presence[row.ID],
			Unspawned:       row.ViewOnly,
		})
	}
	return frames
}
