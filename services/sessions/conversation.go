// conversation.go 是对话读取模型（票 68）的服务层：纯函数“谁在驱动”
// （DriverStateOf）与单条对话的归并（ConversationOf）。本包只读：不写库、
// 不发事件。附加查询失败一律降级（按已知的那一行算、记 Warn），不让详情
// 或列表整体失败（计划 §3 B 第 5 步）。
package sessions

import (
	"context"
	"errors"
	"time"

	"git.podcode.net/podcode/hermes/model"
)

// localWindowActiveWindow 是“没有本机行但本机窗口消息在 60 秒内”的推断
// 窗口（票 68 §0.3；与代理侧 TakeoverActiveWindow 同一口径：严格小于
// 60 秒，恰好 60 秒整已出窗）。
const localWindowActiveWindow = 60 * time.Second

// PublicIDReader 是代理接入码 public_id 的反查能力（票 68，由
// repository/apitoken 实现：PublicIDOf）。
type PublicIDReader interface {
	PublicIDOf(ctx context.Context, userID, tokenID string) (string, error)
}

// AgentPresence 报告某代理 Token 当前是否在线（票 68，由
// services/agentserver.Service 实现）。缺省（nil）时 agent_online 恒 false。
type AgentPresence interface {
	Online(tokenID string) bool
}

// AgentFolderReader 取某代理 Token 最后上报的允许文件夹（票 68，由
// services/agentserver.Service 的 LastAnnounced 适配）：本机行的目录归属
// 与详情里没有网页行时的助手归属都用它。缺省时不做目录覆盖归属。
type AgentFolderReader interface {
	LastFolders(tokenID string) ([]string, bool)
}

// AgentTokenReader 是代理 Token 行的查询能力（票 68，由
// repository/apitoken 实现）：按 public_id 解析助手、列出有效代理接入码
// 决定多个助手覆盖同一目录时的归属顺序。
type AgentTokenReader interface {
	GetAgentTokenByPublicID(ctx context.Context, userID, publicID string, at time.Time) (*model.APIToken, error)
	ListValidAgentTokensByUser(ctx context.Context, userID string, at time.Time) ([]model.APIToken, error)
}

// LocalWindowReader 是最近一条本机窗口消息时刻的读取能力（票 68，由
// repository/agentmessage 实现：LastLocalWindowAt）。
type LocalWindowReader interface {
	LastLocalWindowAt(ctx context.Context, userID, sessionID string) (*time.Time, error)
}

// DriverStateOf 是“谁在驱动”的纯函数（票 68 §1 第 3 条），列表与详情
// 共用。规则（同时成立时按此优先级）：
//
//  1. web_running：网页行存在、view_only=false、ended_at 为空、状态是
//     running 或 waiting、且所属代理在线（agentOnline=true；代理刚断线到
//     数据库把网页行标 ended 之间也不出 web_running，没有在线信息按离线）；
//  2. local_waiting：本机行 followup_until 晚于当前时刻（值守挂起中）；
//  3. local_running：本机行校正后状态是 running 或 waiting；或没有本机行
//     但 60 秒内有 origin=local_window 消息（推断）；
//  4. none：以上都不是（网页行 idle 也算没在跑）。
//
// updated_at 取本机行 last_event_at、网页行 last_event_at、最近一条本机
// 窗口消息时间三者的最大值；全都没有时为 nil。agentOnline 同时由调用方
// 放进 DriverView。
func DriverStateOf(local *model.ClaudeSession, localState string, lastLocalWindowAt *time.Time,
	web *model.ClaudeSession, agentOnline bool, now time.Time) (string, *time.Time) {
	var updated *time.Time
	take := func(t *time.Time) {
		if t == nil {
			return
		}
		if updated == nil || t.After(*updated) {
			v := *t
			updated = &v
		}
	}
	if local != nil {
		take(local.LastEventAt)
	}
	if web != nil {
		take(web.LastEventAt)
	}
	take(lastLocalWindowAt)

	if agentOnline && web != nil && !web.ViewOnly && web.EndedAt == nil &&
		(web.State == model.ClaudeSessionStateRunning || web.State == model.ClaudeSessionStateWaiting) {
		return model.ConversationDriverWebRunning, updated
	}
	if local != nil && localState != model.ClaudeSessionStateEnded &&
		local.FollowupUntil != nil && local.FollowupUntil.After(now) {
		return model.ConversationDriverLocalWaiting, updated
	}
	if local != nil {
		if localState == model.ClaudeSessionStateRunning || localState == model.ClaudeSessionStateWaiting {
			return model.ConversationDriverLocalRunning, updated
		}
		return model.ConversationDriverNone, updated
	}
	if lastLocalWindowAt != nil && now.Sub(*lastLocalWindowAt) < localWindowActiveWindow {
		return model.ConversationDriverLocalRunning, updated
	}
	return model.ConversationDriverNone, updated
}

// ConversationOf 取属主一行所属对话的读取模型（票 68 §2.3）：传同一对话
// 的任一成员行 ID 都得到同一份块。行未知或不属当前用户返回 404 业务错误；
// 附加查询失败降级并按已知的那一行算，记 Warn。
func (s *Service) ConversationOf(ctx context.Context, userID, rowID string) (*model.ConversationView, error) {
	view, err := s.sessions.GetClaudeSessionViewByID(ctx, userID, rowID)
	if err != nil {
		return nil, wrapNotFound(err)
	}
	return s.conversationOfView(ctx, userID, view), nil
}

// conversationOfView 按一条会话视图拼对话读取模型（票 68 §2.3 + 审查第 1、
// 4 条）：本机主行一律取同会话键下最新的 hooks 主行，再按统一归属规则取
// 所属助手的网页行（resolveWebRowForLocal）；跟随行/代理行页面取最新的
// hooks 主行（除非跟随指向子代理行——那不与主会话归并）；子代理行是独立
// 对话，不参与归并。
func (s *Service) conversationOfView(ctx context.Context, userID string, view *model.ClaudeSessionView) *model.ConversationView {
	row := view.ClaudeSession
	ownership := s.newConversationOwnership(ctx, userID)
	var web, local *model.ClaudeSession
	var lastWindow *time.Time
	agentTokenID := ""
	if row.AgentID != "" {
		// 子代理行（agent_id 非空）独立成条，不参与主会话归并。
		r := row
		local = &r
		agentTokenID = ownership.coveringTokenID(row.CWD)
	} else {
		switch view.TokenPurpose {
		case model.APITokenPurposeAgent:
			w := row
			web = &w
			agentTokenID = row.APITokenID
			// 对话归并的历史本机行不受 hooks 接入码撤销影响（票 71 重验：
			// 撤销只停新上报；用不过滤接入码状态的 ListHookMainRows 取同键
			// 最新主行）。
			picked, ok, err := s.latestMainLocalRowByKey(ctx, userID, row.SessionKey)
			if err != nil {
				s.log.Warn("failed to list hook rows for conversation; using web row only",
					"user_id", userID, "session_id", row.ID, "err", err)
			} else if ok {
				// 跟随行指向子代理行时不把子代理并进主会话（票 68 审查第 8 条）。
				followsSubAgent := false
				if row.FollowsSessionID != "" && row.FollowsSessionID != picked.ID {
					subs, serr := s.sessions.ListHookSubAgentRows(ctx, userID)
					if serr != nil {
						s.log.Warn("failed to list subagent rows for conversation",
							"user_id", userID, "session_id", row.ID, "err", serr)
					} else {
						for i := range subs {
							if subs[i].ID == row.FollowsSessionID {
								followsSubAgent = true
								break
							}
						}
					}
				}
				if !followsSubAgent {
					r := picked
					local = &r
				}
			}
			if local == nil && s.localWindow != nil && web != nil {
				at, err := s.localWindow.LastLocalWindowAt(ctx, userID, web.ID)
				if err != nil {
					s.log.Warn("failed to load last local window message for conversation",
						"user_id", userID, "session_id", web.ID, "err", err)
				} else {
					lastWindow = at
				}
			}
		default:
			// hooks 用途或接入码已删除/未知用途：本机主行一律取同键最新主行。
			r := row
			if view.TokenPurpose == model.APITokenPurposeHooks {
				picked, ok, err := s.latestMainLocalRowByKey(ctx, userID, row.SessionKey)
				if err != nil {
					s.log.Warn("failed to list hook rows for conversation; using requested row",
						"user_id", userID, "session_id", row.ID, "err", err)
				} else if ok {
					r = picked
				}
			}
			local = &r
			w, owner := ownership.resolveWebRowForLocal(r)
			web = w
			agentTokenID = owner
		}
	}

	canonical := row
	if web != nil {
		canonical = *web
	} else if local != nil {
		canonical = *local
	}
	ref := model.SessionRefOf(canonical)
	conv := &model.ConversationView{
		ID:           canonical.ID,
		SessionKey:   canonical.SessionKey,
		CWD:          canonical.CWD,
		ProjectName:  canonical.ProjectName,
		Title:        canonical.Title,
		DisplayName:  ref.DisplayName,
		ShortKey:     ref.ShortKey,
		SubAgent:     ref.SubAgent,
		ViewOnly:     canonical.ViewOnly,
		State:        canonical.State,
		CreatedAt:    canonical.CreatedAt,
		AgentID:      "", // 下面按归属规则反查
		WebSessionID: "",
		LocalSessionID: func() string {
			if local != nil {
				return local.ID
			}
			return ""
		}(),
	}
	if web != nil {
		conv.WebSessionID = web.ID
	}
	conv.LastPrompt = s.lastPromptOf(ctx, userID, web)
	conv.RowIDs = rowIDsOf(web, local, row.ID)

	// 助手归属：网页行/归属规则给出的 Token ID 反查 public_id；都没有才是 null。
	agentOnline := false
	if agentTokenID != "" {
		if s.presence != nil {
			agentOnline = s.presence.Online(agentTokenID)
		}
		if s.tokens != nil {
			publicID, err := s.tokens.PublicIDOf(ctx, userID, agentTokenID)
			if err != nil {
				if !errors.Is(err, model.ErrNotFound) {
					s.log.Warn("failed to resolve agent public id for conversation",
						"user_id", userID, "session_id", row.ID, "token_id", agentTokenID, "err", err)
				}
			} else {
				conv.AgentID = publicID
			}
		}
	}

	localState := ""
	if local != nil {
		localState = EffectiveSessionState(local.State, local.EndedAt, 0)
	}
	driverState, updatedAt := DriverStateOf(local, localState, lastWindow, web, agentOnline, s.clock.Now())
	conv.Driver = model.DriverView{
		State:       driverState,
		AgentOnline: agentOnline,
		UpdatedAt:   updatedAt,
	}
	return conv
}

// latestMainLocalRowByKey 取属主某会话键下最新的 hooks 主行（agent_id 为空；
// 子代理行不参与）。走 ListHookMainRows（不按接入码撤销过滤）：对话归并的
// 历史成员不因撤销 hooks 接入码而消失（票 71 重验）。
func (s *Service) latestMainLocalRowByKey(ctx context.Context, userID, sessionKey string) (model.ClaudeSession, bool, error) {
	rows, err := s.sessions.ListHookMainRows(ctx, userID)
	if err != nil {
		return model.ClaudeSession{}, false, err
	}
	var best *model.ClaudeSession
	for i := range rows {
		r := rows[i]
		if r.AgentID != "" || r.SessionKey != sessionKey {
			continue
		}
		if best == nil || newerHookRow(&r, best) {
			cp := r
			best = &cp
		}
	}
	if best == nil {
		return model.ClaudeSession{}, false, nil
	}
	return *best, true, nil
}

// rowIDsOf 拼成员行 ID 集合（网页行在前、本机行在后，去重且保持顺序）；
// 两者都没有时兜底用 fallbackID（理论上不会走到）。
func rowIDsOf(web, local *model.ClaudeSession, fallbackID string) []string {
	out := make([]string, 0, 2)
	add := func(id string) {
		if id == "" {
			return
		}
		for _, existing := range out {
			if existing == id {
				return
			}
		}
		out = append(out, id)
	}
	if web != nil {
		add(web.ID)
	}
	if local != nil {
		add(local.ID)
	}
	if len(out) == 0 {
		add(fallbackID)
	}
	return out
}

// coveringTokenID 按目录归属规则找第一个覆盖 cwd 的有效代理 Token（与
// pickFollowAgent 同一 Token 清单顺序，与 agentserver 的归属一致）。
// 依赖缺省或查询失败时返回空串（归属降级为 null），只记 Warn。
func (s *Service) coveringTokenID(ctx context.Context, userID, cwd string) string {
	if cwd == "" || s.agentTokens == nil || s.agentFolders == nil {
		return ""
	}
	toks, err := s.agentTokens.ListValidAgentTokensByUser(ctx, userID, s.clock.Now())
	if err != nil {
		s.log.Warn("failed to list agent tokens for conversation ownership",
			"user_id", userID, "cwd", cwd, "err", err)
		return ""
	}
	return firstCoveringTokenID(toks, cwd, s.agentFolders)
}

// firstCoveringTokenID 在给定 Token 清单里按顺序挑第一个最后上报的允许
// 文件夹覆盖 cwd 的 Token；没有返回空串。纯函数（folders 取法经接口注入）。
func firstCoveringTokenID(toks []model.APIToken, cwd string, folders AgentFolderReader) string {
	if cwd == "" || folders == nil {
		return ""
	}
	for _, tok := range toks {
		got, ok := folders.LastFolders(tok.ID)
		if ok && underWhitelist(cwd, got) {
			return tok.ID
		}
	}
	return ""
}
