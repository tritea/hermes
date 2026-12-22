// conversation_list.go 是对话列表（GET /agent/conversations，票 68 §2.1）的
// 服务层：按助手 Token 取网页行、被链接的本机行与目录覆盖的无链接本机行，
// 按会话键归并成一条对话，再按 folder/subtree/open 过滤、按 updated_at
// 倒序（并列按 id）排序分页，并补 pending_requests 与校正后的 state。
package sessions

import (
	"context"
	"errors"
	"sort"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// 对话列表的分页缺省与上限（票 68 §2.1：默认 50、上限 100）。
const (
	ConversationsDefaultLimit = 50
	ConversationsMaxLimit     = 100
)

// ListConversationsInput 是对话列表的查询参数（票 68 §2.1）。
type ListConversationsInput struct {
	Folder  string
	Subtree bool
	Open    bool
	Page    int
	Limit   int
}

// ConversationListInput 是 ListConversationsInput 的别名（便于调用方按
// 接口名书写）。
type ConversationListInput = ListConversationsInput

// conversationEntry 是归并中的一条对话：规范行（网页行优先，否则本机行）
// 与成员行指针，排序分页后拼成 ConversationView。
type conversationEntry struct {
	canonical  model.ClaudeSession
	web        *model.ClaudeSession
	local      *model.ClaudeSession
	localState string
	lastWindow *time.Time
	conv       model.ConversationView
}

// ListConversations 分页返回属主某远程助手名下的一条条对话（票 68 §2.1）。
// 归属规则：网页行是该助手 Token 名下 agent_id 为空的全部行（含只读
// 跟随行）；本机行是被这些网页行 follows_session_id 指向的，加上没有任何
// 跟随行指向且目录在该助手最后上报的允许文件夹内（多个助手都覆盖时归
// Token 清单里第一个覆盖的）的本机行；同键匹配该助手网页行的无链接本机行
// 也归并（票 65 之前接管留下的行）。子代理行（agent_id 非空）独立成条。
func (s *Service) ListConversations(ctx context.Context, userID, agentID string, in ListConversationsInput) ([]model.ConversationView, int64, error) {
	if agentID == "" {
		return nil, 0, services.ValidationError([]model.FieldIssue{{Field: "agent_id", Rule: "required"}})
	}
	if in.Page < 1 {
		in.Page = 1
	}
	if in.Limit <= 0 {
		in.Limit = ConversationsDefaultLimit
	}
	if in.Limit > ConversationsMaxLimit {
		in.Limit = ConversationsMaxLimit
	}
	if s.agentTokens == nil || s.sessions == nil {
		return nil, 0, services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
	now := s.clock.Now()
	tok, err := s.agentTokens.GetAgentTokenByPublicID(ctx, userID, agentID, now)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, 0, services.NewError(404, model.CodeNotFound, "资源不存在，或不属于当前用户")
		}
		return nil, 0, err
	}

	webRows, err := s.sessions.ListWebRowsByToken(ctx, userID, tok.ID)
	if err != nil {
		return nil, 0, err
	}
	subAgentRows, err := s.sessions.ListHookSubAgentRows(ctx, userID)
	if err != nil {
		s.log.Warn("failed to list subagent hook rows for conversations; skipping them",
			"user_id", userID, "token_id", tok.ID, "err", err)
		subAgentRows = nil
	}
	ownership := s.newConversationOwnership(ctx, userID)
	mainRows, err := s.sessions.ListHookMainRows(ctx, userID)
	if err != nil {
		s.log.Warn("failed to list hook main rows for conversations; skipping them",
			"user_id", userID, "token_id", tok.ID, "err", err)
		mainRows = nil
	}

	webByKey := make(map[string]*model.ClaudeSession, len(webRows))
	for i := range webRows {
		r := webRows[i]
		webByKey[r.SessionKey] = &r
	}
	subAgentIDs := make(map[string]bool, len(subAgentRows))
	for i := range subAgentRows {
		subAgentIDs[subAgentRows[i].ID] = true
	}
	// 本机主行按统一归属规则筛选：只有归属该助手的主行进它的列表（归属
	// 规则见 conversation_owner.go），按会话键取 last_event_at 最新的一条。
	localBest := map[string]*model.ClaudeSession{}
	addLocal := func(r model.ClaudeSession) {
		cur, ok := localBest[r.SessionKey]
		if !ok || newerHookRow(&r, cur) {
			copied := r
			localBest[r.SessionKey] = &copied
		}
	}
	for i := range mainRows {
		r := mainRows[i]
		if ownership.ownerTokenOfLocal(r) != tok.ID {
			continue
		}
		addLocal(r)
	}

	agentOnline := false
	if s.presence != nil {
		agentOnline = s.presence.Online(tok.ID)
	}

	entries := make([]*conversationEntry, 0, len(webRows)+len(localBest)+len(subAgentRows))
	attachedLocalKeys := map[string]bool{}
	for i := range webRows {
		r := webRows[i]
		w := r
		var localPtr *model.ClaudeSession
		// 跟随行指向子代理行时不要把子代理并进主会话（票 68 审查第 8 条）。
		followsSubAgent := r.FollowsSessionID != "" && subAgentIDs[r.FollowsSessionID]
		if !followsSubAgent {
			if l, ok := localBest[r.SessionKey]; ok {
				localPtr = l
				attachedLocalKeys[r.SessionKey] = true
			}
		}
		entries = append(entries, &conversationEntry{canonical: w, web: &w, local: localPtr})
	}
	for key, l := range localBest {
		if attachedLocalKeys[key] {
			continue
		}
		localCopy := *l
		entries = append(entries, &conversationEntry{canonical: localCopy, local: &localCopy})
	}
	for i := range subAgentRows {
		r := subAgentRows[i]
		if ownership.coveringTokenID(r.CWD) != tok.ID {
			continue
		}
		localCopy := r
		entries = append(entries, &conversationEntry{canonical: localCopy, local: &localCopy})
	}

	out := make([]*conversationEntry, 0, len(entries))
	for _, e := range entries {
		if in.Folder != "" {
			if in.Subtree {
				if !underWhitelist(e.canonical.CWD, []string{in.Folder}) {
					continue
				}
			} else if !sameDir(e.canonical.CWD, in.Folder) {
				continue
			}
		}
		if in.Open {
			if e.web == nil || e.web.EndedAt != nil {
				continue
			}
			switch e.web.State {
			case model.ClaudeSessionStateRunning, model.ClaudeSessionStateWaiting, model.ClaudeSessionStateIdle:
			default:
				continue
			}
		}
		if e.local != nil {
			e.localState = EffectiveSessionState(e.local.State, e.local.EndedAt, 0)
		}
		if e.local == nil && e.web != nil && s.localWindow != nil {
			at, err := s.localWindow.LastLocalWindowAt(ctx, userID, e.web.ID)
			if err != nil {
				if !errors.Is(err, model.ErrNotFound) {
					s.log.Warn("failed to load last local window message for conversation list",
						"user_id", userID, "session_id", e.web.ID, "err", err)
				}
			} else {
				e.lastWindow = at
			}
		}
		ref := model.SessionRefOf(e.canonical)
		e.conv = model.ConversationView{
			ID:           e.canonical.ID,
			SessionKey:   e.canonical.SessionKey,
			CWD:          e.canonical.CWD,
			ProjectName:  e.canonical.ProjectName,
			Title:        e.canonical.Title,
			DisplayName:  ref.DisplayName,
			ShortKey:     ref.ShortKey,
			SubAgent:     ref.SubAgent,
			ViewOnly:     e.canonical.ViewOnly,
			State:        e.canonical.State,
			CreatedAt:    e.canonical.CreatedAt,
			AgentID:      tok.PublicID,
			WebSessionID: "",
			LocalSessionID: func() string {
				if e.local != nil {
					return e.local.ID
				}
				return ""
			}(),
			RowIDs: rowIDsOf(e.web, e.local, e.canonical.ID),
		}
		if e.web != nil {
			e.conv.WebSessionID = e.web.ID
		}
		e.conv.LastPrompt = s.lastPromptOf(ctx, userID, e.web)
		driverState, updatedAt := DriverStateOf(e.local, e.localState, e.lastWindow, e.web, agentOnline, now)
		e.conv.Driver = model.DriverView{State: driverState, AgentOnline: agentOnline, UpdatedAt: updatedAt}
		out = append(out, e)
	}

	sort.SliceStable(out, func(i, j int) bool {
		ti, tj := out[i].conv.Driver.UpdatedAt, out[j].conv.Driver.UpdatedAt
		switch {
		case ti == nil && tj == nil:
			return out[i].conv.ID < out[j].conv.ID
		case ti == nil:
			return false
		case tj == nil:
			return true
		case ti.Equal(*tj):
			return out[i].conv.ID < out[j].conv.ID
		default:
			return ti.After(*tj)
		}
	})

	total := int64(len(out))
	offset := (in.Page - 1) * in.Limit
	if offset > len(out) {
		offset = len(out)
	}
	end := offset + in.Limit
	if end > len(out) {
		end = len(out)
	}
	pageEntries := out[offset:end]
	views := make([]model.ClaudeSessionView, 0, len(pageEntries))
	for _, e := range pageEntries {
		views = append(views, model.ClaudeSessionView{ClaudeSession: e.canonical})
	}
	corrected, err := s.correctViews(ctx, userID, views)
	if err != nil {
		return nil, 0, err
	}
	items := make([]model.ConversationView, 0, len(pageEntries))
	for i, e := range pageEntries {
		conv := e.conv
		conv.State = corrected[i].ClaudeSession.State
		conv.PendingRequests = corrected[i].PendingRequests
		items = append(items, conv)
	}
	return items, total, nil
}

// newerHookRow 报告 a 是否比 b 更新（last_event_at 最新优先；空值排后；
// 并列时 created_at 更新优先）。
func newerHookRow(a, b *model.ClaudeSession) bool {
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
