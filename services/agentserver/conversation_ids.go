// conversation_ids.go 是对话列表与可续开列表共用的“会话键 → 规范行 ID”
// 解析（票 68 §2.2，审查第 4、8 条）：与 services/sessions 的归属规则同
// 一套——一条本机主行所属助手取最新指向它的网页行所属助手（没有指向时取
// Token 清单里第一个覆盖其目录的助手，再没有则退回同会话键已有网页行的
// 第一个助手），再取该助手的同会话键网页行；没有网页行时规范行是本机行。
// 指向子代理行的网页行不并进主会话。没有对应行的键在 map 里缺席（前端
// 按 null 输出，即“只在电脑上”）。
package agentserver

import (
	"context"
	"errors"

	"git.podcode.net/podcode/hermes/model"
)

// resolveConversationIDs 返回 keys 里每个会话键对应的规范行 ID（票 68
// §2.2）。查询失败降级（记 Warn，按已读到的数据继续），不拖垮可续开列表。
func (s *Service) resolveConversationIDs(ctx context.Context, userID, tokenID string, keys []string) map[string]string {
	out := make(map[string]string, len(keys))
	if len(keys) == 0 || s.sessionAdmin == nil {
		return out
	}
	wanted := make(map[string]bool, len(keys))
	for _, k := range keys {
		if k != "" {
			wanted[k] = true
		}
	}
	if len(wanted) == 0 {
		return out
	}

	subAgents, err := s.sessionAdmin.ListHookSubAgentRows(ctx, userID)
	if err != nil {
		s.log.Warn("failed to list subagent rows for conversation ids", "user_id", userID, "token_id", tokenID, "err", err)
		subAgents = nil
	}
	subAgentIDs := make(map[string]bool, len(subAgents))
	for i := range subAgents {
		subAgentIDs[subAgents[i].ID] = true
	}

	webByToken := map[string][]model.ClaudeSession{}
	webRows, err := s.sessionAdmin.ListWebRowsByToken(ctx, userID, tokenID)
	if err != nil {
		s.log.Warn("failed to list web rows for conversation ids", "user_id", userID, "token_id", tokenID, "err", err)
	} else {
		webByToken[tokenID] = webRows
	}
	// 某助手名下同键网页行（跳过指向子代理行的跟随行）。
	webRowOfTokenKey := func(tokID, key string) *model.ClaudeSession {
		rows, cached := webByToken[tokID]
		if !cached {
			rows, err = s.sessionAdmin.ListWebRowsByToken(ctx, userID, tokID)
			if err != nil {
				s.log.Warn("failed to list web rows of token for conversation ids",
					"user_id", userID, "token_id", tokID, "err", err)
				webByToken[tokID] = nil
				return nil
			}
			webByToken[tokID] = rows
		}
		for i := range rows {
			r := rows[i]
			if r.SessionKey != key {
				continue
			}
			if r.FollowsSessionID != "" && subAgentIDs[r.FollowsSessionID] {
				return nil // 指向子代理行的跟随行不并进主会话
			}
			return &r
		}
		return nil
	}

	webByKey := map[string]string{}
	for i := range webRows {
		r := webRows[i]
		if !wanted[r.SessionKey] {
			continue
		}
		if r.FollowsSessionID != "" && subAgentIDs[r.FollowsSessionID] {
			continue
		}
		if _, exists := webByKey[r.SessionKey]; !exists {
			webByKey[r.SessionKey] = r.ID
		}
	}

	// 最新创建的指向网页行（清单已按 created_at 从新到旧排序）。
	pointerToken := map[string]string{}
	followRows, err := s.sessionAdmin.ListFollowRowsByUser(ctx, userID)
	if err != nil {
		s.log.Warn("failed to list follow rows for conversation ids", "user_id", userID, "token_id", tokenID, "err", err)
	} else {
		for i := range followRows {
			r := followRows[i]
			if r.FollowsSessionID == "" {
				continue
			}
			if _, exists := pointerToken[r.FollowsSessionID]; exists {
				continue
			}
			pointerToken[r.FollowsSessionID] = r.APITokenID
		}
	}

	var validToks []model.APIToken
	tokensLoaded := false
	loadTokens := func() error {
		if tokensLoaded {
			return nil
		}
		tokensLoaded = true
		if s.agentTokens == nil {
			return errors.New("agent token reader not configured")
		}
		toks, err := s.agentTokens.ListValidAgentTokensByUser(ctx, userID, s.clock.Now())
		if err != nil {
			s.log.Warn("failed to list valid agent tokens for conversation ids", "user_id", userID, "err", err)
			return err
		}
		validToks = toks
		return nil
	}
	firstCovering := func(cwd string) string {
		if err := loadTokens(); err != nil {
			return ""
		}
		return firstCoveringAgentIn(validToks, cwd, s.LastAnnounced)
	}
	firstSameKeyWebToken := func(key string) string {
		if err := loadTokens(); err != nil {
			return ""
		}
		for _, tok := range validToks {
			if webRowOfTokenKey(tok.ID, key) != nil {
				return tok.ID
			}
		}
		return ""
	}

	// 只有归属当前助手的本机主行才计入；同键多条取最新的一条。
	localBest := map[string]*model.ClaudeSession{}
	mainRows, err := s.sessionAdmin.ListHookMainRows(ctx, userID)
	if err != nil {
		s.log.Warn("failed to list hook main rows for conversation ids", "user_id", userID, "token_id", tokenID, "err", err)
	} else {
		for i := range mainRows {
			r := mainRows[i]
			if !wanted[r.SessionKey] {
				continue
			}
			owner := pointerToken[r.ID]
			if owner == "" {
				owner = firstCovering(r.CWD)
			}
			if owner == "" {
				owner = firstSameKeyWebToken(r.SessionKey)
			}
			if owner != tokenID {
				continue
			}
			if cur, ok := localBest[r.SessionKey]; !ok || newerAgentHookRow(&r, cur) {
				copied := r
				localBest[r.SessionKey] = &copied
			}
		}
	}

	for k := range wanted {
		if id, ok := webByKey[k]; ok {
			out[k] = id
			continue // 网页行优先为规范行
		}
		if l, ok := localBest[k]; ok {
			out[k] = l.ID
		}
	}
	return out
}

// firstCoveringAgentIn 在 Token 清单里按顺序找第一个最后上报的白名单覆盖
// cwd 的 Token ID；没有返回空串。folders 由调用方注入（Service 上为
// LastAnnounced）。
func firstCoveringAgentIn(toks []model.APIToken, cwd string, lastAnnounced func(string) (AnnouncedWhitelist, bool)) string {
	if cwd == "" || lastAnnounced == nil {
		return ""
	}
	for _, tok := range toks {
		ann, ok := lastAnnounced(tok.ID)
		if ok && UnderWhitelist(cwd, ann.Folders) {
			return tok.ID
		}
	}
	return ""
}

// newerAgentHookRow 报告 a 是否比 b 更新（last_event_at 最新优先；空值排后；
// 并列时 created_at 更新优先）。
func newerAgentHookRow(a, b *model.ClaudeSession) bool {
	switch {
	case a.LastEventAt != nil && b.LastEventAt == nil:
		return true
	case a.LastEventAt == nil && b.LastEventAt != nil:
		return false
	case a.LastEventAt != nil && b.LastEventAt != nil && !a.LastEventAt.Equal(*b.LastEventAt):
		return a.LastEventAt.After(*b.LastEventAt)
	}
	return a.CreatedAt.After(b.CreatedAt)
}
