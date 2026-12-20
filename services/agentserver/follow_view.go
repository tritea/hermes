// follow_view.go 是“不接管就能看”（票 65，spec 决策 79）的服务器侧：
// 让远程助手只读跟随一条本机对话或可续开的电脑上的条目——建一条只读跟随行
// （归远程助手接入码、建行即 ended、view_only=true），在线时下发
// session.follow（不起进程、不占并发名额、不过 60 秒接管守卫）。两种入口：
// 有本机行的本机对话（follows_session_id 指向本机行）与没有 Hermes 行的电脑
// 条目（follows_session_id 为空，靠 view_only 标记识别）。
package agentserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// FollowInput 是只读跟随的请求定位：LocalSessionID（本机对话行 ID）与
// SessionKey+CWD（电脑条目）二选一，两者都给或都不给回 400。
type FollowInput struct {
	LocalSessionID string
	SessionKey     string
	CWD            string
}

// FollowResult 是只读跟随的回应：FollowRowID 是跟随行 ID（同键既有非只读
// 代理行时是那一行的 ID）；Online 为 false 时表示行已建、帧未发（代理离线）。
type FollowResult struct {
	FollowRowID string
	Online      bool
}

// FollowLocalSession 是 POST /agent/sessions/follow 的业务处理（票 65）：
// 校验归属与定位 → 对同一目标幂等查找/建只读跟随行 → 在线时预检白名单并
// 下发 session.follow（每次在线调用都重发，帧由代理侧去重）。
func (s *Service) FollowLocalSession(ctx context.Context, userID, agentID string, in FollowInput) (FollowResult, error) {
	hasLocal := in.LocalSessionID != ""
	hasEntry := in.SessionKey != "" || in.CWD != ""
	if hasLocal && hasEntry {
		return FollowResult{}, services.ValidationError([]model.FieldIssue{
			{Field: "local_session_id", Rule: "exclusive"},
		})
	}
	if !hasLocal && !hasEntry {
		return FollowResult{}, services.ValidationError([]model.FieldIssue{
			{Field: "local_session_id", Rule: "required"},
		})
	}
	tok, err := s.agentToken(ctx, userID, agentID)
	if err != nil {
		return FollowResult{}, err
	}
	if s.sessionAdmin == nil || s.sessions == nil {
		return FollowResult{}, internalErr()
	}

	sessionKey, cwd, projectName, title, followsID, err := s.followTarget(ctx, userID, in, hasLocal)
	if err != nil {
		return FollowResult{}, err
	}
	if strings.TrimSpace(cwd) == "" {
		return FollowResult{}, services.NewError(409, model.CodeConflict, "会话没有工作目录，无法跟随")
	}
	if utf8.RuneCountInString(cwd) > 512 {
		return FollowResult{}, services.NewError(409, model.CodeConflict, "会话目录过长，无法跟随")
	}
	// 与代理侧 isCanonicalSessionUUID 同一把尺子（36 字符且可解析）：不合
	// 形态的帧代理会静默不登记，服务器提前说清。
	if len(sessionKey) != 36 {
		return FollowResult{}, services.NewError(409, model.CodeConflict, "会话标识不是有效的 UUID，无法跟随")
	}
	if _, err := uuid.Parse(sessionKey); err != nil {
		return FollowResult{}, services.NewError(409, model.CodeConflict, "会话标识不是有效的 UUID，无法跟随")
	}

	online := s.registry.Online(tok.ID)
	row, err := s.findFollowRow(ctx, userID, tok, hasLocal, followsID, sessionKey)
	if err != nil {
		return FollowResult{}, err
	}
	// 票 65 审查：先做白名单预检、通过了再建行——目录不在允许范围时不留下
	// 无法跟随的行，也不在每次重连都下发一帧被丢弃的跟随。
	if online {
		checkCWD := cwd
		if row != nil {
			checkCWD = row.CWD
		}
		if err := s.precheckWhitelist(tok.ID, checkCWD); err != nil {
			return FollowResult{}, err
		}
	}
	if row == nil {
		row, err = s.createFollowRow(ctx, userID, tok, followsID, sessionKey, cwd, projectName, title)
		if err != nil {
			return FollowResult{}, err
		}
		if online && row.CWD != cwd {
			// 并发撞键回读到既有行：按既有行自己的目录再预检一次。
			if err := s.precheckWhitelist(tok.ID, row.CWD); err != nil {
				return FollowResult{}, err
			}
		}
	}
	result := FollowResult{FollowRowID: row.ID}
	if !online {
		return result, nil // 离线：行已建、帧未发；恢复在线由连接时的 follow 清单补齐
	}
	importHistory := false
	if s.store != nil {
		has, err := s.store.HasMessages(ctx, userID, row.ID)
		if err != nil {
			s.log.Warn("failed to check agent messages for follow import_history",
				"row_id", row.ID, "err", err)
		} else {
			importHistory = !has
		}
	}
	if !s.registry.Send(tok.ID, Frame{
		Type:            FrameSessionFollow,
		ClaudeSessionID: row.SessionKey,
		SessionRowID:    row.ID,
		Cwd:             row.CWD,
		ImportHistory:   importHistory,
		Unspawned:       row.ViewOnly,
	}) {
		return FollowResult{}, offlineErr()
	}
	result.Online = true
	return result, nil
}

// followTarget 解析跟随目标的会话键/目录/项目名/标题与本机行指向：本机行
// 模式校验属主、Token 用途必须是 hooks（不是本机对话回 409 conflict）并复制
// 本机行字段；电脑条目模式取请求的键与目录。
func (s *Service) followTarget(ctx context.Context, userID string, in FollowInput, hasLocal bool) (sessionKey, cwd, projectName, title, followsID string, err error) {
	if !hasLocal {
		return in.SessionKey, in.CWD, model.ProjectNameFromCWD(in.CWD), "", "", nil
	}
	local, err := s.sessions.GetOwnedSession(ctx, userID, in.LocalSessionID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return "", "", "", "", "", notFoundErr()
		}
		return "", "", "", "", "", fmt.Errorf("failed to load local session for follow: %w", err)
	}
	purpose, err := s.sessions.TokenPurposeByID(ctx, userID, local.APITokenID)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("failed to load local session token purpose: %w", err)
	}
	if purpose != model.APITokenPurposeHooks {
		return "", "", "", "", "", services.NewError(409, model.CodeConflict, "这不是本机对话，不能按本机对话跟随")
	}
	if local.AgentID != "" {
		// 子代理行（agent_id 非空）是独立对话，不走本机对话跟随入口，
		// 避免建出的跟随行把子代理并进主会话。
		return "", "", "", "", "", services.NewError(409, model.CodeConflict, "子代理的对话不能这样打开")
	}
	return local.SessionKey, local.CWD, local.ProjectName, local.Title, local.ID, nil
}

// findFollowRow 幂等查找只读跟随行（票 65）：本机行按 (属主, 代理 Token,
// follows_session_id, view_only) 查；电脑条目按 (属主, 代理 Token,
// session_key, view_only) 查。没有返回 (nil, nil)。
func (s *Service) findFollowRow(ctx context.Context, userID string, tok *model.APIToken,
	hasLocal bool, followsID, sessionKey string) (*model.ClaudeSession, error) {
	var (
		row *model.ClaudeSession
		err error
	)
	if hasLocal {
		row, err = s.sessionAdmin.GetViewOnlyRowOfLocal(ctx, userID, tok.ID, followsID)
	} else {
		row, err = s.sessionAdmin.GetViewOnlyRowByKey(ctx, userID, tok.ID, sessionKey)
	}
	if err == nil {
		return row, nil
	}
	if !errors.Is(err, model.ErrNotFound) {
		return nil, fmt.Errorf("failed to find existing view-only row: %w", err)
	}
	return nil, nil
}

// createFollowRow 新建只读跟随行（票 65）：并发或同键已有非只读代理行时
// CreateViewOnlyRow 回读既有行并返回它（不改既有行——它是票 65 前接管留下
// 的真实远程对话）。
func (s *Service) createFollowRow(ctx context.Context, userID string, tok *model.APIToken,
	followsID, sessionKey, cwd, projectName, title string) (*model.ClaudeSession, error) {
	now := s.clock.Now()
	fresh := &model.ClaudeSession{
		ID:               uuid.NewString(),
		UserID:           userID,
		APITokenID:       tok.ID,
		SessionKey:       sessionKey,
		AgentID:          "",
		CWD:              cwd,
		ProjectName:      projectName,
		Title:            title,
		State:            model.ClaudeSessionStateEnded,
		EndedAt:          &now,
		FirstSeenAt:      now,
		CreatedAt:        now,
		FollowsSessionID: followsID,
		ViewOnly:         true,
	}
	created, _, err := s.sessionAdmin.CreateViewOnlyRow(ctx, fresh)
	if err != nil {
		return nil, fmt.Errorf("failed to create view-only row: %w", err)
	}
	return created, nil
}

// readOnlyFollowErr 是只读跟随行被直接发话/切换模型时的 409（票 65 审查）：
// 只读行不能起进程，接管只走 session.resume。
func readOnlyFollowErr() error {
	return services.NewError(409, model.CodeConflict, "这是只读跟随的对话，要接着聊请先接管")
}
