// hook_follow.go 是票 66 方案 E 的服务器侧：本机对话上报登记之后自动为它
// 建/复用只读跟随行并下发 session.follow，用户不必点“看进展”。挑选规则见
// 规划 §0 第 9 条：属主全部有效代理接入码里，最后上报的白名单覆盖该 cwd 的
// 是候选；在线的优先，多个在线取清单里的第一个；没有候选就什么都不做。
// 建行、幂等、白名单预检、下发帧全部复用票 65 的 FollowLocalSession。
package agentserver

import (
	"context"

	"git.podcode.net/podcode/hermes/model"
)

// AutoFollowFromHook 是 ingest.FollowTrigger 的服务端实现（票 66 方案 E）：
// 按规则挑一台远程助手，为本机行建/复用只读跟随行并下发 session.follow。
// hookTokenID 与 sessionKey 不参与挑选，只留给日志。任何错误只记 Warn，
// 调用方不等待、不受影响。
func (s *Service) AutoFollowFromHook(ctx context.Context, userID, hookTokenID, localRowID, sessionKey, cwd string) {
	if localRowID == "" || cwd == "" {
		return
	}
	if s.agentTokens == nil {
		s.log.Warn("auto follow skipped: agent token reader not configured",
			"user_id", userID, "hook_token_id", hookTokenID,
			"local_row_id", localRowID, "session_key", sessionKey)
		return
	}
	toks, err := s.agentTokens.ListValidAgentTokensByUser(ctx, userID, s.clock.Now())
	if err != nil {
		s.log.Warn("failed to list agent tokens for auto follow",
			"user_id", userID, "hook_token_id", hookTokenID,
			"local_row_id", localRowID, "session_key", sessionKey, "err", err)
		return
	}
	chosen, ok := s.pickFollowAgent(toks, cwd)
	if !ok {
		return
	}
	if _, err := s.FollowLocalSession(ctx, userID, chosen.PublicID,
		FollowInput{LocalSessionID: localRowID}); err != nil {
		s.log.Warn("auto follow from hook failed",
			"user_id", userID, "hook_token_id", hookTokenID,
			"local_row_id", localRowID, "session_key", sessionKey,
			"agent_id", chosen.PublicID, "cwd", cwd, "err", err)
	}
}

// pickFollowAgent 按清单顺序挑候选：最后上报的白名单覆盖 cwd 的才入选；
// 有在线的取第一个在线的，否则取第一个离线候选（仍会建行，不发帧）。
func (s *Service) pickFollowAgent(toks []model.APIToken, cwd string) (model.APIToken, bool) {
	var firstOffline model.APIToken
	hasOffline := false
	for _, tok := range toks {
		ann, ok := s.LastAnnounced(tok.ID)
		if !ok || !UnderWhitelist(cwd, ann.Folders) {
			continue
		}
		if s.registry.Online(tok.ID) {
			return tok, true
		}
		if !hasOffline {
			firstOffline = tok
			hasOffline = true
		}
	}
	return firstOffline, hasOffline
}
