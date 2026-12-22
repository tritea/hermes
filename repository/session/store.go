// Package session 是 Claude 会话的数据访问（GORM，system-design 1.2）。
// 唯一键是 (api_token_id, session_key, agent_id)：同一会话标识复用同一行。
// 仓储只提供带属主条件的方法，不提供按主键直取的通用方法（ADR-0006）；
// 接口定义在使用它的 services/ingest 包里。
package session

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// Store 是 Claude 会话的仓储实现。db 是默认连接；事务经由 context 传播
// （pkg/dbtx），本包不自己开启事务。
type Store struct {
	db *gorm.DB
}

// NewStore 返回仓储实现。db 由装配层传入。
func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

// CreateClaudeSession 插入一条会话行。唯一键 (api_token_id, session_key,
// agent_id) 由数据库约束保证，并发撞键返回 gorm.ErrDuplicatedKey 的包装
// 错误，由 UpsertClaudeSessionByKey 兜底。
func (s *Store) CreateClaudeSession(ctx context.Context, sess *model.ClaudeSession) error {
	if err := dbtx.From(ctx, s.db).Create(sess).Error; err != nil {
		return fmt.Errorf("failed to create claude session: %w", err)
	}
	return nil
}

// GetClaudeSessionByKey 按唯一键取属主的一条会话；查不到、不属于该用户
// 或不是该 Token 上报的都返回 model.ErrNotFound（不泄露是否存在）。
func (s *Store) GetClaudeSessionByKey(ctx context.Context, userID, tokenID, sessionKey, agentID string) (*model.ClaudeSession, error) {
	var row model.ClaudeSession
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND api_token_id = ? AND session_key = ? AND agent_id = ?",
			userID, tokenID, sessionKey, agentID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("claude session %s/%s/%s 不存在: %w", tokenID, sessionKey, agentID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get claude session by key: %w", err)
	}
	return &row, nil
}

// UpsertClaudeSessionByKey 复用或创建会话行：已有就按 patch 更新并返回
// 原行，没有就插入 fresh（patch 同时合进 fresh——首个入口事件带来的
// 字段与登记落到同一行）。并发下两边同时首见同一会话时，插入撞唯一键
// 会退回更新路径——同一会话标识永远只有一行。
// created 报告本次是否新建。
func (s *Store) UpsertClaudeSessionByKey(ctx context.Context, fresh *model.ClaudeSession, patch model.ClaudeSessionPatch) (*model.ClaudeSession, bool, error) {
	row, err := s.GetClaudeSessionByKey(ctx, fresh.UserID, fresh.APITokenID, fresh.SessionKey, fresh.AgentID)
	if err == nil {
		updated, err := s.patchRow(ctx, row, patch)
		if err != nil {
			return nil, false, err
		}
		return updated, false, nil
	}
	if !errors.Is(err, model.ErrNotFound) {
		return nil, false, err
	}
	inserted := withPatch(*fresh, patch)
	if err := s.CreateClaudeSession(ctx, &inserted); err != nil {
		if !errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, false, err
		}
		// 撞键：并发首见同一会话，退回更新既有行。
		row, err := s.GetClaudeSessionByKey(ctx, fresh.UserID, fresh.APITokenID, fresh.SessionKey, fresh.AgentID)
		if err != nil {
			return nil, false, err
		}
		updated, err := s.patchRow(ctx, row, patch)
		if err != nil {
			return nil, false, err
		}
		return updated, false, nil
	}
	return &inserted, true, nil
}

// withPatch 把 patch 合进 fresh 的副本（不改动调用方的结构体）。
func withPatch(fresh model.ClaudeSession, patch model.ClaudeSessionPatch) model.ClaudeSession {
	if patch.CWD != nil {
		fresh.CWD = *patch.CWD
	}
	if patch.ProjectName != nil {
		fresh.ProjectName = *patch.ProjectName
	}
	if patch.Title != nil {
		fresh.Title = *patch.Title
	}
	if patch.PermissionMode != nil {
		fresh.PermissionMode = *patch.PermissionMode
	}
	if patch.State != "" {
		fresh.State = patch.State
	}
	if patch.LastLocalPromptAt != nil {
		at := *patch.LastLocalPromptAt
		fresh.LastLocalPromptAt = &at
	}
	if patch.LastEventAt != nil {
		at := *patch.LastEventAt
		fresh.LastEventAt = &at
	}
	switch patch.Followup {
	case model.FollowupOpen:
		at := patch.FollowupAt
		fresh.FollowupUntil = &at
	case model.FollowupClear:
		fresh.FollowupUntil = nil
	case model.FollowupUnchanged:
	}
	switch patch.End {
	case model.EndEnded:
		at := patch.EndAt
		fresh.EndedAt = &at
	case model.EndResumed:
		fresh.EndedAt = nil
	case model.EndUnchanged:
	}
	return fresh
}

// patchRow 把 patch 翻译成带唯一键条件的 UPDATE 并返回改动后的行。
func (s *Store) patchRow(ctx context.Context, row *model.ClaudeSession, patch model.ClaudeSessionPatch) (*model.ClaudeSession, error) {
	fields := map[string]any{}
	if patch.CWD != nil {
		fields["cwd"] = *patch.CWD
	}
	if patch.ProjectName != nil {
		fields["project_name"] = *patch.ProjectName
	}
	if patch.Title != nil {
		fields["title"] = *patch.Title
	}
	if patch.PermissionMode != nil {
		fields["permission_mode"] = *patch.PermissionMode
	}
	if patch.State != "" {
		fields["state"] = patch.State
	}
	if patch.LastLocalPromptAt != nil {
		fields["last_local_prompt_at"] = *patch.LastLocalPromptAt
	}
	if patch.LastEventAt != nil {
		fields["last_event_at"] = *patch.LastEventAt
	}
	switch patch.Followup {
	case model.FollowupOpen:
		fields["followup_until"] = patch.FollowupAt
	case model.FollowupClear:
		fields["followup_until"] = nil
	case model.FollowupUnchanged:
	}
	switch patch.End {
	case model.EndEnded:
		fields["ended_at"] = patch.EndAt
	case model.EndResumed:
		fields["ended_at"] = nil
	case model.EndUnchanged:
	}
	if len(fields) == 0 {
		return row, nil
	}
	result := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("user_id = ? AND api_token_id = ? AND session_key = ? AND agent_id = ?",
			row.UserID, row.APITokenID, row.SessionKey, row.AgentID).
		Updates(fields)
	if err := result.Error; err != nil {
		return nil, fmt.Errorf("failed to patch claude session: %w", err)
	}
	if result.RowsAffected == 0 {
		return nil, fmt.Errorf("failed to patch claude session: %w", model.ErrConflict)
	}
	return s.GetClaudeSessionByKey(ctx, row.UserID, row.APITokenID, row.SessionKey, row.AgentID)
}

// GetClaudeSessionByID 按行 ID 取属主的一条会话；查不到或不属于该用户
// 一律 model.ErrNotFound（不泄露是否存在，api.md 第 2 节）。指令与会话
// 接口用它校验会话归属（api.md 第 8 节）。
func (s *Store) GetClaudeSessionByID(ctx context.Context, userID, sessionID string) (*model.ClaudeSession, error) {
	var row model.ClaudeSession
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND id = ?", userID, sessionID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("claude session %s 不存在: %w", sessionID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get claude session by id: %w", err)
	}
	return &row, nil
}

// GetSessionRefsByIDs 批量取属主的会话标识摘要（票 03，services/notices
// 的 SessionRefReader）：一条 IN 查询，user_id 条件保证只回自己的会话行
// （ADR-0006）。查不到的 ID（已被到期清理）不在返回的 map 里，由调用方
// 按"只带 id 的空块"处理。ids 为空时直接返回空 map，不发查询。
func (s *Store) GetSessionRefsByIDs(ctx context.Context, userID string, ids []string) (map[string]model.SessionRef, error) {
	refs := make(map[string]model.SessionRef, len(ids))
	if len(ids) == 0 {
		return refs, nil
	}
	var rows []model.ClaudeSession
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND id IN ?", userID, ids).
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list claude sessions by ids: %w", err)
	}
	for i := range rows {
		refs[rows[i].ID] = model.SessionRefOf(rows[i])
	}
	return refs, nil
}

// GetClaudeSessionViewByID 取属主的一条会话视图（会话行加来源 Token 名与
// 用途），查不到或不属于该用户一律 model.ErrNotFound。
func (s *Store) GetClaudeSessionViewByID(ctx context.Context, userID, sessionID string) (*model.ClaudeSessionView, error) {
	row, err := s.GetClaudeSessionByID(ctx, userID, sessionID)
	if err != nil {
		return nil, err
	}
	name, purpose, err := s.tokenMetaOf(ctx, userID, row.APITokenID)
	if err != nil {
		return nil, err
	}
	return &model.ClaudeSessionView{ClaudeSession: *row, TokenName: name, TokenPurpose: purpose}, nil
}

// ListClaudeSessionViewsByUser 分页取属主的会话视图，最近活动的在前
// （api.md 第 8 节 GET /sessions）。state 非空时按会话状态过滤
// （system-design 2.3 的封闭词汇）。
func (s *Store) ListClaudeSessionViewsByUser(ctx context.Context, userID, state string, page, limit int) ([]model.ClaudeSessionView, int64, error) {
	// 票 65：只读跟随行不进任何 state 过滤下的列表（聊天页签树与"已接管"
	// 投影都不该看到它）。
	query := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("user_id = ? AND view_only = ?", userID, false)
	if state != "" {
		query = query.Where("state = ?", state)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("failed to count claude sessions: %w", err)
	}
	var rows []model.ClaudeSession
	offset := (page - 1) * limit
	err := query.
		Order("COALESCE(last_event_at, created_at) DESC").
		Offset(offset).Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list claude sessions: %w", err)
	}
	views := make([]model.ClaudeSessionView, 0, len(rows))
	for i := range rows {
		name, purpose, err := s.tokenMetaOf(ctx, userID, rows[i].APITokenID)
		if err != nil {
			return nil, 0, err
		}
		views = append(views, model.ClaudeSessionView{ClaudeSession: rows[i], TokenName: name, TokenPurpose: purpose})
	}
	return views, total, nil
}

// tokenMetaOf 取属主一条 Token 的名字与用途：会话列表的"来源 Token"列与
// source 判定（票 02：用途是 agent 的会话行就是远程会话）。已撤销或已过期
// 的接入码视为不存在（票 68 收尾审查：interject 的 enabled 判定依赖用途，
// 撤销后应降级为不可插话）。Token 行被并发删除时按空名字与 hooks 用途
// 兜底——hook 是默认来源，不让整个列表失败。
func (s *Store) tokenMetaOf(ctx context.Context, userID, tokenID string) (string, string, error) {
	var row struct {
		Name    string
		Purpose string
	}
	err := dbtx.From(ctx, s.db).Model(&model.APIToken{}).
		Select("name", "purpose").
		Where("user_id = ? AND id = ? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)",
			userID, tokenID, time.Now()).
		Scan(&row).Error
	if err != nil {
		return "", "", fmt.Errorf("failed to get token meta: %w", err)
	}
	return row.Name, row.Purpose, nil
}

// GetOwnedSession 取属主的一行会话（票 02 指令通道的 AgentSessionReader 半边）：
// 与 GetClaudeSessionByID 同一查询、同一属主语义，方法名对齐 agentserver
// 侧的接口形状（接口定义在使用方）。
func (s *Store) GetOwnedSession(ctx context.Context, userID, rowID string) (*model.ClaudeSession, error) {
	return s.GetClaudeSessionByID(ctx, userID, rowID)
}

// GetOwnedSessionByAgentKey 按 (属主, 代理 Token, claude 会话键) 取一行
// （票 05b 原地续开）：会话键只在同一 Token 作用域内唯一，必须带
// api_token_id 条件；查不到返回 model.ErrNotFound。
func (s *Store) GetOwnedSessionByAgentKey(ctx context.Context, userID, tokenID, sessionKey string) (*model.ClaudeSession, error) {
	var row model.ClaudeSession
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND api_token_id = ? AND session_key = ?", userID, tokenID, sessionKey).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("claude session %s/%s 不存在: %w", tokenID, sessionKey, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get claude session by agent key: %w", err)
	}
	return &row, nil
}

// GetOwnedSessionBySessionKey 按 (属主, claude 会话键) 取最近的一行（票 05b
// 分叉续开的源行）：终端交互会话由 hook 上报，绑定的可能是 hooks Token——
// 分叉源只要求属于当前用户。同一会话键理论上可能有多行（不同 Token），
// 取最近的创建行作为源（cwd 与上下文一致）。
func (s *Store) GetOwnedSessionBySessionKey(ctx context.Context, userID, sessionKey string) (*model.ClaudeSession, error) {
	var row model.ClaudeSession
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND session_key = ?", userID, sessionKey).
		Order("created_at DESC, id DESC").
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("claude session %s 不存在: %w", sessionKey, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get claude session by session key: %w", err)
	}
	return &row, nil
}

// CountRunningSessionsByTokens 统计属主在给定 Token 名下进行中（state=running
// 且未结束）的会话数（票 05b 代理面板的 running_sessions；票 16 收紧口径，
// spec 决策 24）：一轮跑完的会话是 idle——它还活着但没在干活，把空闲也算
// 成"运行中"会让面板数字虚高，所以这里只认 running。一条 GROUP BY，不做
// N+1。没有会话的 Token 不出现在 map 里，调用方按 0 处理。
func (s *Store) CountRunningSessionsByTokens(ctx context.Context, userID string, tokenIDs []string) (map[string]int64, error) {
	counts := make(map[string]int64, len(tokenIDs))
	if len(tokenIDs) == 0 {
		return counts, nil
	}
	var rows []struct {
		APITokenID string
		Count      int64
	}
	err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Select("api_token_id, COUNT(*) AS count").
		Where("user_id = ? AND api_token_id IN ? AND state = ? AND ended_at IS NULL", userID, tokenIDs, model.ClaudeSessionStateRunning).
		Group("api_token_id").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to count running sessions by tokens: %w", err)
	}
	for _, row := range rows {
		counts[row.APITokenID] = row.Count
	}
	return counts, nil
}

// AgentSessionKeysOwned 批量报告 keys 里哪些是当前用户 purpose=agent Token
// 名下的会话键（票 05b 的 interactive 判定）：一条 IN + JOIN，属主条件与
// Token 用途都内建在查询里（ADR-0006）。返回集合；空 keys 不发查询。
func (s *Store) AgentSessionKeysOwned(ctx context.Context, userID string, keys []string) (map[string]bool, error) {
	return s.sessionKeysOwnedByPurpose(ctx, userID, keys, model.APITokenPurposeAgent)
}

// HookSessionKeysOwned 与 AgentSessionKeysOwned 同形，只认 purpose=hooks 的
// 会话行（票 47，spec 决策 53）：可续开列表用它把终端里跑的 Claude Code
// （hook 上报的 transcript）从"远程对话"候选里剔除——它们归本机对话页签。
func (s *Store) HookSessionKeysOwned(ctx context.Context, userID string, keys []string) (map[string]bool, error) {
	return s.sessionKeysOwnedByPurpose(ctx, userID, keys, model.APITokenPurposeHooks)
}

// sessionKeysOwnedByPurpose 是两种归属查询的共用实现：属主 + Token 用途 +
// 会话键三者同时匹配才算认领。
func (s *Store) sessionKeysOwnedByPurpose(ctx context.Context, userID string, keys []string, purpose string) (map[string]bool, error) {
	owned := make(map[string]bool, len(keys))
	if len(keys) == 0 {
		return owned, nil
	}
	var found []string
	err := dbtx.From(ctx, s.db).Table("claude_sessions AS cs").
		Joins("JOIN api_tokens AS t ON t.id = cs.api_token_id").
		Where("cs.user_id = ? AND t.user_id = ? AND t.purpose = ? AND cs.session_key IN ?",
			userID, userID, purpose, keys).
		Pluck("cs.session_key", &found).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query owned %s session keys: %w", purpose, err)
	}
	for _, key := range found {
		owned[key] = true
	}
	return owned, nil
}

// ListHookRowsBySessionKey 列出属主某会话键下属主 hooks 用途（终端 Claude
// Code）的会话行（票 67 插话的本机行解析，票 71 重验收紧）：只认仍有效的
// hooks 接入码——已撤销（revoked_at 非空）或已过期的不算“仍有有效 hooks
// 接入码的本机行”，与详情 interject/插话接口的“没装 hook”判定一致。
// 对话归并的历史本机行不受此限（用 ListHookMainRows）。按 last_event_at
// 最新的在前（多个 hooks 接入码会在同一会话键上有多行，取最近的一条）。
// last_event_at 可空：NULLS LAST 让有事件的行排在前。空结果返回空切片，
// 不是错误。
func (s *Store) ListHookRowsBySessionKey(ctx context.Context, userID, sessionKey string) ([]model.ClaudeSession, error) {
	var rows []model.ClaudeSession
	err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Joins("JOIN api_tokens ON api_tokens.id = claude_sessions.api_token_id AND api_tokens.user_id = ? AND api_tokens.purpose = ? AND api_tokens.revoked_at IS NULL AND (api_tokens.expires_at IS NULL OR api_tokens.expires_at > ?)",
			userID, model.APITokenPurposeHooks, time.Now()).
		Where("claude_sessions.user_id = ? AND claude_sessions.session_key = ?", userID, sessionKey).
		Order("claude_sessions.last_event_at DESC NULLS LAST, claude_sessions.created_at DESC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list hook rows by session key: %w", err)
	}
	return rows, nil
}

// TokenPurposeByID 取属主一条 Token 行的用途（票 02 指令通道的
// AgentSessionReader 半边）：source=agent 判定。已撤销或已过期的接入码
// 视为不存在（票 68 收尾审查：interject 的 409 与 commands 的 409 都依赖
// 用途判定）。Token 行不存在或已删除时按 hooks 兜底——hook 是默认来源，
// 缺行按"不是代理会话"处理是安全侧。
func (s *Store) TokenPurposeByID(ctx context.Context, userID, tokenID string) (string, error) {
	var purpose string
	err := dbtx.From(ctx, s.db).Model(&model.APIToken{}).
		Select("purpose").
		Where("user_id = ? AND id = ? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)",
			userID, tokenID, time.Now()).
		Scan(&purpose).Error
	if err != nil {
		return "", fmt.Errorf("failed to get token purpose: %w", err)
	}
	return purpose, nil
}

// UpdateAgentSessionState 更新属主一行会话（票 02，agentserver 的
// SessionStateWriter 半边）：claude 会话键（分叉续开的新 ID 落到目标行）、
// 映射后的行状态与结束时间点。running/idle 上报会清 ended_at（会话活着），
// ended 上报记 ended_at。sessionKey 为空不改键。
func (s *Store) UpdateAgentSessionState(ctx context.Context, userID, rowID, sessionKey, state string, endedAt *time.Time) error {
	fields := map[string]any{
		"state": state,
	}
	if sessionKey != "" {
		fields["session_key"] = sessionKey
	}
	if endedAt != nil {
		fields["ended_at"] = *endedAt
	} else {
		fields["ended_at"] = nil
	}
	result := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("user_id = ? AND id = ?", userID, rowID).
		Updates(fields)
	if err := result.Error; err != nil {
		return fmt.Errorf("failed to update agent session state: %w", err)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("agent session %s 不存在: %w", rowID, model.ErrNotFound)
	}
	return nil
}

// UpdateAgentSessionModel 更新属主一行会话的模型与推理强度（票 58）：
// 两列一起写（切换成功后的行即新值；空串清空）。不存在/不属该属主回
// model.ErrNotFound（与 UpdateAgentSessionState 同一写法）。
func (s *Store) UpdateAgentSessionModel(ctx context.Context, userID, rowID, modelName, effort string) error {
	result := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("user_id = ? AND id = ?", userID, rowID).
		Updates(map[string]any{"model": modelName, "effort": effort})
	if err := result.Error; err != nil {
		return fmt.Errorf("failed to update agent session model: %w", err)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("agent session %s 不存在: %w", rowID, model.ErrNotFound)
	}
	return nil
}

// GetViewOnlyRowOfLocal 取属主某代理 Token 名下指向某本机行的只读跟随行
// （票 65）：按 (属主, 代理 Token, follows_session_id, view_only=true) 查；
// 查不到返回 model.ErrNotFound。
func (s *Store) GetViewOnlyRowOfLocal(ctx context.Context, userID, tokenID, localRowID string) (*model.ClaudeSession, error) {
	var row model.ClaudeSession
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND api_token_id = ? AND follows_session_id = ? AND view_only = ?",
			userID, tokenID, localRowID, true).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("view-only row of local session %s does not exist: %w", localRowID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get view-only row of local session: %w", err)
	}
	return &row, nil
}

// GetViewOnlyRowByKey 取属主某代理 Token 名下某会话键的只读跟随行（票 65，
// 电脑条目的入口）：按 (属主, 代理 Token, session_key, view_only=true) 查；
// 查不到返回 model.ErrNotFound。
func (s *Store) GetViewOnlyRowByKey(ctx context.Context, userID, tokenID, sessionKey string) (*model.ClaudeSession, error) {
	var row model.ClaudeSession
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND api_token_id = ? AND session_key = ? AND view_only = ?",
			userID, tokenID, sessionKey, true).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("view-only row of session key %s does not exist: %w", sessionKey, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get view-only row by key: %w", err)
	}
	return &row, nil
}

// CreateViewOnlyRow 插入一条只读跟随行（票 65）：并发撞唯一键
// (api_token_id, session_key, agent_id) 时回读同键既有行（可能是只读跟随行，
// 也可能是票 65 前接管留下的普通远程行），不改它，返回 created=false。
func (s *Store) CreateViewOnlyRow(ctx context.Context, row *model.ClaudeSession) (*model.ClaudeSession, bool, error) {
	if err := dbtx.From(ctx, s.db).Create(row).Error; err != nil {
		if !errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, false, fmt.Errorf("failed to create view-only row: %w", err)
		}
		existing, err := s.GetOwnedSessionByAgentKey(ctx, row.UserID, row.APITokenID, row.SessionKey)
		if err != nil {
			return nil, false, fmt.Errorf("failed to load existing row after view-only duplicate: %w", err)
		}
		return existing, false, nil
	}
	return row, true, nil
}

// FollowRowIDOfLocal 返回属主某本机行当前的跟随行 ID（票 65，详情字段）：
// 按 follows_session_id 查最近创建的一行，没有返回空串（不是错误）。
func (s *Store) FollowRowIDOfLocal(ctx context.Context, userID, localRowID string) (string, error) {
	var row model.ClaudeSession
	err := dbtx.From(ctx, s.db).
		Select("id").
		Where("user_id = ? AND follows_session_id = ?", userID, localRowID).
		Order("created_at DESC, id DESC").
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("failed to get follow row id of local session: %w", err)
	}
	return row.ID, nil
}

// UpdateAgentSessionStateFromViewOnly 是只读跟随行第一次起进程时的合并更新
// （票 65 审查）：去掉 view_only、同步本机行标题、写新状态合并为一次 UPDATE，
// 避免两步之间失败留下"view_only 为假且已结束"的空白远程对话。sessionKey
// 为空不改键；title 非空指针时同写。不存在或非属主回 model.ErrNotFound。
func (s *Store) UpdateAgentSessionStateFromViewOnly(ctx context.Context, userID, rowID, sessionKey, state string, endedAt *time.Time, title *string) error {
	fields := map[string]any{
		"state":     state,
		"view_only": false,
	}
	if sessionKey != "" {
		fields["session_key"] = sessionKey
	}
	if endedAt != nil {
		fields["ended_at"] = *endedAt
	} else {
		fields["ended_at"] = nil
	}
	if title != nil {
		fields["title"] = *title
	}
	result := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("user_id = ? AND id = ?", userID, rowID).
		Updates(fields)
	if err := result.Error; err != nil {
		return fmt.Errorf("failed to update view-only agent session state: %w", err)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("agent session %s 不存在: %w", rowID, model.ErrNotFound)
	}
	return nil
}

// TouchViewOnlySessionLastEventAt 刷新一条只读跟随行的 last_event_at（票 65
// 审查，messages.append 成功落库后调用）：只动 view_only=true 的行，非只读
// 行不受影响也不报错；清理据此按"最后一次同步 30 天后"删除无关联跟随行。
func (s *Store) TouchViewOnlySessionLastEventAt(ctx context.Context, userID, rowID string, at time.Time) error {
	err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("user_id = ? AND id = ? AND view_only = ?", userID, rowID, true).
		Update("last_event_at", at).Error
	if err != nil {
		return fmt.Errorf("failed to touch view-only session last_event_at: %w", err)
	}
	return nil
}

// ClearViewOnly 去掉一行的只读跟随标记（票 65，代理首次上报非 ended 状态时）：
// view_only=false，title 非空指针时同写本机行当前标题；不存在或非属主回
// model.ErrNotFound。follows_session_id 保留（关联与清理要用）。
func (s *Store) ClearViewOnly(ctx context.Context, userID, rowID string, title *string) error {
	fields := map[string]any{"view_only": false}
	if title != nil {
		fields["title"] = *title
	}
	result := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("user_id = ? AND id = ?", userID, rowID).
		Updates(fields)
	if err := result.Error; err != nil {
		return fmt.Errorf("failed to clear view-only flag: %w", err)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("session %s does not exist: %w", rowID, model.ErrNotFound)
	}
	return nil
}

// ListAgentSessionRowsByToken 列出一个代理 Token 名下 cwd 非空的全部会话
// 行（票 64：认证通过后按行下发 session.follow 的清单来源）。只读不改、
// 不分状态（跟随不挑状态），按 created_at 升序——帧序稳定，重复连接的顺
// 序一致。空 cwd 的行不入清单（没有工作目录就无从跟随）。
func (s *Store) ListAgentSessionRowsByToken(ctx context.Context, tokenID string) ([]model.ClaudeSession, error) {
	var rows []model.ClaudeSession
	err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("api_token_id = ? AND cwd <> ''", tokenID).
		Order("created_at ASC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list agent session rows by token: %w", err)
	}
	return rows, nil
}

// ListActiveAgentSessions 列出属主名下全部活跃（running/waiting/idle）且
// 来源为代理 Token（join api_tokens.purpose='agent'）的会话行（票 23
// "停止全部"的清单来源）。只返回代理通道需要的列；属主条件内建。
func (s *Store) ListActiveAgentSessions(ctx context.Context, userID string) ([]model.ClaudeSession, error) {
	var rows []model.ClaudeSession
	err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("claude_sessions.user_id = ? AND claude_sessions.state IN ? AND claude_sessions.ended_at IS NULL",
			userID, []string{model.ClaudeSessionStateRunning, model.ClaudeSessionStateWaiting, model.ClaudeSessionStateIdle}).
		Joins("JOIN api_tokens ON api_tokens.id = claude_sessions.api_token_id AND api_tokens.user_id = ? AND api_tokens.purpose = ?",
			userID, model.APITokenPurposeAgent).
		Order("claude_sessions.created_at ASC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list active agent sessions: %w", err)
	}
	return rows, nil
}

// EndActiveSessionsByToken 把一个代理 Token 名下未结束的会话标记结束
// （票 02：代理连接下线时 web 显示离线）。只动 running/waiting 且未记
// 结束的行——idle 的行不动（会话还在等下一条消息，代理重启后可 resume），
// 已 ended 的行不动（幂等）。返回被结束的行（票 35：对每行发布
// agent.session_ended 需要知道结束了哪些行与行属主，诊断与发布共用一份）。
//
// 先查后改（仓库既有写法，不用 RETURNING——SQLite 与 SQL Server 方言都
// 兼容）：候选集只取 running/waiting 且未记结束的行；更新仍按同一状态
// 条件收敛（防查改之间状态漂移的行被误标）；再读回终态作返回清单——
// 查改之间被并发路径（代理上报 exited/error 等）收尾的行也算"已结束"，
// 页面照样要收敛；仍在跑的行不进清单，不发"已结束"事件。
func (s *Store) EndActiveSessionsByToken(ctx context.Context, tokenID string, at time.Time) ([]model.ClaudeSession, error) {
	var candidates []model.ClaudeSession
	if err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("api_token_id = ? AND state IN ? AND ended_at IS NULL", tokenID, []string{model.ClaudeSessionStateRunning, model.ClaudeSessionStateWaiting}).
		Find(&candidates).Error; err != nil {
		return nil, fmt.Errorf("failed to list active sessions for end by token: %w", err)
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	ids := make([]string, len(candidates))
	for i := range candidates {
		ids[i] = candidates[i].ID
	}
	result := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("id IN ? AND state IN ? AND ended_at IS NULL", ids, []string{model.ClaudeSessionStateRunning, model.ClaudeSessionStateWaiting}).
		Updates(map[string]any{"state": model.ClaudeSessionStateEnded, "ended_at": at})
	if err := result.Error; err != nil {
		return nil, fmt.Errorf("failed to end active sessions by token: %w", err)
	}
	var ended []model.ClaudeSession
	if err := dbtx.From(ctx, s.db).
		Where("id IN ? AND state = ?", ids, model.ClaudeSessionStateEnded).
		Order("created_at ASC").
		Find(&ended).Error; err != nil {
		return nil, fmt.Errorf("failed to read back ended sessions: %w", err)
	}
	return ended, nil
}
