// conversation_owner.go 是对话读取模型的统一归属/规范行解析（票 68 审查
// 第 1、4 条）：列表、详情与本包内的归属判断共用同一套规则。
//
// 一条本机行（hooks 主行，agent_id 为空）所属助手：
//  1. 有网页行以 follows_session_id 指向它 → 取最新创建的那条网页行所属
//     助手（同一本机行有多条指向时取 created_at 最新的）；
//  2. 没有跟随行指向 → 取 Token 清单里第一个最后上报的允许文件夹覆盖其
//     cwd 的助手；
//  3. 仍没有（覆盖信息缺失）→ 退回同会话键已有网页行的第一个助手（票 65
//     之前接管留下的行，与列表旧行为一致）。
//
// 规范行解析：先按归属规则找到所属助手，再取该助手的同会话键网页行；
// 没有网页行时规范行就是本机行自己。
package sessions

import (
	"context"

	"git.podcode.net/podcode/hermes/model"
)

type conversationOwnership struct {
	s      *Service
	ctx    context.Context
	userID string

	tokensLoaded bool
	tokensOK     bool
	validToks    []model.APIToken

	pointersLoaded bool
	pointers       map[string]*model.ClaudeSession // 本机行 ID → 最新指向它的网页行

	webRowsByToken map[string][]model.ClaudeSession
	webRowsFailed  map[string]bool
}

func (s *Service) newConversationOwnership(ctx context.Context, userID string) *conversationOwnership {
	return &conversationOwnership{
		s:              s,
		ctx:            ctx,
		userID:         userID,
		webRowsByToken: map[string][]model.ClaudeSession{},
		webRowsFailed:  map[string]bool{},
	}
}

// loadValidTokens 读属主全部有效代理 Token（目录归属顺序）。
func (o *conversationOwnership) loadValidTokens() {
	if o.tokensLoaded {
		return
	}
	o.tokensLoaded = true
	if o.s.agentTokens == nil || o.s.agentFolders == nil {
		return
	}
	toks, err := o.s.agentTokens.ListValidAgentTokensByUser(o.ctx, o.userID, o.s.clock.Now())
	if err != nil {
		o.s.log.Warn("failed to list agent tokens for conversation ownership",
			"user_id", o.userID, "err", err)
		return
	}
	o.validToks = toks
	o.tokensOK = true
}

// loadPointers 读属主全部跟随指引网页行（已按 created_at 从新到旧排序），
// 每个本机行取第一条指向它的网页行作为“最新”。
func (o *conversationOwnership) loadPointers() {
	if o.pointersLoaded {
		return
	}
	o.pointersLoaded = true
	o.pointers = map[string]*model.ClaudeSession{}
	if o.s.sessions == nil {
		return
	}
	rows, err := o.s.sessions.ListFollowRowsByUser(o.ctx, o.userID)
	if err != nil {
		o.s.log.Warn("failed to list follow rows for conversation ownership",
			"user_id", o.userID, "err", err)
		return
	}
	for i := range rows {
		r := rows[i]
		if r.FollowsSessionID == "" {
			continue
		}
		if _, exists := o.pointers[r.FollowsSessionID]; exists {
			continue // 清单已按最新在前：只留第一条
		}
		copied := r
		o.pointers[r.FollowsSessionID] = &copied
	}
}

func (o *conversationOwnership) pointerFor(localID string) *model.ClaudeSession {
	o.loadPointers()
	return o.pointers[localID]
}

// webRowByTokenAndKey 取某助手 Token 名下同会话键的网页行（agent_id 为空）。
func (o *conversationOwnership) webRowByTokenAndKey(tokenID, sessionKey string) *model.ClaudeSession {
	if o.s.sessions == nil || tokenID == "" || sessionKey == "" {
		return nil
	}
	rows, cached := o.webRowsByToken[tokenID]
	if !cached {
		if o.webRowsFailed[tokenID] {
			return nil
		}
		var err error
		rows, err = o.s.sessions.ListWebRowsByToken(o.ctx, o.userID, tokenID)
		if err != nil {
			o.webRowsFailed[tokenID] = true
			o.s.log.Warn("failed to list web rows of token for conversation",
				"user_id", o.userID, "token_id", tokenID, "err", err)
			return nil
		}
		o.webRowsByToken[tokenID] = rows
	}
	for i := range rows {
		if rows[i].SessionKey == sessionKey {
			copied := rows[i]
			return &copied
		}
	}
	return nil
}

// coveringTokenID 取 Token 清单里第一个最后上报的允许文件夹覆盖 cwd 的
// 助手；没有返回空串。
func (o *conversationOwnership) coveringTokenID(cwd string) string {
	o.loadValidTokens()
	if !o.tokensOK {
		return ""
	}
	return firstCoveringTokenID(o.validToks, cwd, o.s.agentFolders)
}

// ownerTokenOfLocal 按统一归属规则取本机主行所属助手 Token ID。
func (o *conversationOwnership) ownerTokenOfLocal(local model.ClaudeSession) string {
	if local.AgentID != "" {
		return "" // 子代理行独立，不参与主会话归属
	}
	if p := o.pointerFor(local.ID); p != nil {
		return p.APITokenID
	}
	if tok := o.coveringTokenID(local.CWD); tok != "" {
		return tok
	}
	// 覆盖信息缺失时的兜底：同会话键已有网页行的第一个助手（票 65 之前
	// 接管留下的行）。
	o.loadValidTokens()
	if !o.tokensOK {
		return ""
	}
	for _, tok := range o.validToks {
		if o.webRowByTokenAndKey(tok.ID, local.SessionKey) != nil {
			return tok.ID
		}
	}
	return ""
}

// resolveWebRowForLocal 解析本机主行的规范网页行与所属助手：先按归属规则
// 选助手，再取该助手的同会话键网页行；没有网页行返回 (nil, owner)。
func (o *conversationOwnership) resolveWebRowForLocal(local model.ClaudeSession) (*model.ClaudeSession, string) {
	owner := o.ownerTokenOfLocal(local)
	if owner == "" {
		return nil, ""
	}
	if web := o.webRowByTokenAndKey(owner, local.SessionKey); web != nil {
		return web, owner
	}
	if p := o.pointerFor(local.ID); p != nil && p.SessionKey == local.SessionKey {
		copied := *p
		return &copied, owner
	}
	return nil, owner
}
