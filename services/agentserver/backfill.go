// backfill.go 是票 68 审查第 3、4 条要求的按助手令牌补齐：某令牌在本次
// 进程里第一次上报非空允许文件夹后，只给“归属该助手”的无链接 hooks 主行
// 建只读跟随行（与目录归属规则一致，不让别的助手把本机行抢走）。由
// internal/app 的服务器启动路径调用，幂等、失败只记日志。
package agentserver

import (
	"context"

	"git.podcode.net/podcode/hermes/model"
)

// BackfillFollowForToken 给属主名下归属该助手令牌的无链接 hooks 主行建
// 只读跟随行（票 68 审查第 3、4 条）：逐条走 FollowLocalSession（同一套
// 校验、幂等与发帧）；归属规则为 Token 清单里第一个允许文件夹覆盖其 cwd
// 的助手（覆盖信息缺失时退回同会话键已有网页行的第一个助手），只有归属
// 正好是该令牌时才建。返回尝试处理的条数；失败只记日志。
func (s *Service) BackfillFollowForToken(ctx context.Context, tok model.APIToken) int {
	if s.sessionAdmin == nil || s.agentTokens == nil {
		return 0
	}
	rows, err := s.sessionAdmin.ListUnlinkedHookRows(ctx, tok.UserID)
	if err != nil {
		s.log.Warn("failed to list unlinked hook rows for follow backfill",
			"user_id", tok.UserID, "token_id", tok.ID, "err", err)
		return 0
	}
	if len(rows) == 0 {
		return 0
	}
	validToks, err := s.agentTokens.ListValidAgentTokensByUser(ctx, tok.UserID, s.clock.Now())
	if err != nil {
		s.log.Warn("failed to list agent tokens for follow backfill",
			"user_id", tok.UserID, "token_id", tok.ID, "err", err)
		return 0
	}
	webByToken := map[string][]model.ClaudeSession{}
	firstSameKeyWebToken := func(key string) string {
		for _, candidate := range validToks {
			rows, cached := webByToken[candidate.ID]
			if !cached {
				rows, err = s.sessionAdmin.ListWebRowsByToken(ctx, tok.UserID, candidate.ID)
				if err != nil {
					s.log.Warn("failed to list web rows of token for follow backfill",
						"user_id", tok.UserID, "token_id", candidate.ID, "err", err)
					webByToken[candidate.ID] = nil
					continue
				}
				webByToken[candidate.ID] = rows
			}
			for i := range rows {
				if rows[i].SessionKey == key {
					return candidate.ID
				}
			}
		}
		return ""
	}

	processed := 0
	for i := range rows {
		row := rows[i]
		if row.CWD == "" {
			continue
		}
		owner := firstCoveringAgentIn(validToks, row.CWD, s.LastAnnounced)
		if owner == "" {
			owner = firstSameKeyWebToken(row.SessionKey)
		}
		if owner != tok.ID {
			continue
		}
		processed++
		if _, err := s.FollowLocalSession(ctx, tok.UserID, tok.PublicID,
			FollowInput{LocalSessionID: row.ID}); err != nil {
			s.log.Warn("follow backfill failed",
				"user_id", tok.UserID, "token_id", tok.ID, "local_row_id", row.ID, "err", err)
		}
	}
	return processed
}
