// conversation.go 是对话读取模型（票 68）的会话行查询：网页行、被网页行
// 链接的本机行与没有任何跟随行指向的 hooks 主行。全部带属主条件（ADR-0006）；
// 只读，不改库。
package session

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// ListWebRowsByToken 列出属主某代理 Token 名下 agent_id 为空（含只读跟随行
// view_only=true）的全部网页行（票 68 §2.1）。唯一键保证同一 session_key
// 每个 Token 至多一行。按创建时间升序返回稳定顺序。
func (s *Store) ListWebRowsByToken(ctx context.Context, userID, tokenID string) ([]model.ClaudeSession, error) {
	var rows []model.ClaudeSession
	err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("user_id = ? AND api_token_id = ? AND agent_id = ''", userID, tokenID).
		Order("created_at ASC, id ASC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list web rows by token: %w", err)
	}
	return rows, nil
}

// ListHookRowsLinkedToToken 列出属主某代理 Token 名下网页行的
// follows_session_id 所指向的本机行（hooks 用途、agent_id 为空）。用子查询
// 表达跨表条件，SQLite 与 PostgreSQL 都成立。
func (s *Store) ListHookRowsLinkedToToken(ctx context.Context, userID, tokenID string) ([]model.ClaudeSession, error) {
	linked := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Select("follows_session_id").
		Where("user_id = ? AND api_token_id = ? AND follows_session_id <> ''", userID, tokenID)
	var rows []model.ClaudeSession
	err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Joins("JOIN api_tokens ON api_tokens.id = claude_sessions.api_token_id AND api_tokens.user_id = ? AND api_tokens.purpose = ?",
			userID, model.APITokenPurposeHooks).
		Where("claude_sessions.user_id = ? AND claude_sessions.agent_id = '' AND claude_sessions.id IN (?)", userID, linked).
		Order("claude_sessions.last_event_at DESC NULLS LAST, claude_sessions.created_at DESC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list hook rows linked to token: %w", err)
	}
	return rows, nil
}

// ListHookMainRows 列出属主全部 hooks 主行（agent_id 为空），last_event_at
// 最新的在前（票 68 审查第 4 条：归属规则统一后按归属助手筛选本机成员）。
func (s *Store) ListHookMainRows(ctx context.Context, userID string) ([]model.ClaudeSession, error) {
	var rows []model.ClaudeSession
	err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Joins("JOIN api_tokens ON api_tokens.id = claude_sessions.api_token_id AND api_tokens.user_id = ? AND api_tokens.purpose = ?",
			userID, model.APITokenPurposeHooks).
		Where("claude_sessions.user_id = ? AND claude_sessions.agent_id = ''", userID).
		Order("claude_sessions.last_event_at DESC NULLS LAST, claude_sessions.created_at DESC, claude_sessions.id DESC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list hook main rows: %w", err)
	}
	return rows, nil
}

// ListFollowRowsByUser 列出属主全部带 follows_session_id 指向的网页行
// （agent_id 为空），按创建时间从新到旧（票 68 审查第 4 条：同一条本机行
// 有多条跟随行时取最新创建的那条所属助手）。
func (s *Store) ListFollowRowsByUser(ctx context.Context, userID string) ([]model.ClaudeSession, error) {
	var rows []model.ClaudeSession
	err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("user_id = ? AND agent_id = '' AND follows_session_id <> ''", userID).
		Order("created_at DESC, id DESC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list follow rows by user: %w", err)
	}
	return rows, nil
}

// ListUnlinkedHookRows 列出属主没有任何跟随行指向的 hooks 主行（agent_id
// 为空，票 68 §3 B 第 9 步启动补齐与列表本机行归属用）。"跟随行指向"按
// claude_sessions.follows_session_id 是否等于该行 ID 判定（接管后的网页行
// 保留指向，同样算已关联）。
func (s *Store) ListUnlinkedHookRows(ctx context.Context, userID string) ([]model.ClaudeSession, error) {
	pointed := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Select("follows_session_id").
		Where("user_id = ? AND follows_session_id <> ''", userID)
	var rows []model.ClaudeSession
	err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Joins("JOIN api_tokens ON api_tokens.id = claude_sessions.api_token_id AND api_tokens.user_id = ? AND api_tokens.purpose = ?",
			userID, model.APITokenPurposeHooks).
		Where("claude_sessions.user_id = ? AND claude_sessions.agent_id = '' AND claude_sessions.id NOT IN (?)", userID, pointed).
		Order("claude_sessions.last_event_at DESC NULLS LAST, claude_sessions.created_at DESC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list unlinked hook rows: %w", err)
	}
	return rows, nil
}

// ListAllUnlinkedHookRows 列出全部属主没有跟随行指向的 hooks 主行（票 68
// 启动补齐的后台维护查询，与 repository/cleanup 同一全表语义，不带属主
// 条件；调用方按 UserID 分组逐条处理）。
func (s *Store) ListAllUnlinkedHookRows(ctx context.Context) ([]model.ClaudeSession, error) {
	pointed := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Select("follows_session_id").
		Where("follows_session_id <> ''")
	var rows []model.ClaudeSession
	err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Joins("JOIN api_tokens ON api_tokens.id = claude_sessions.api_token_id AND api_tokens.user_id = claude_sessions.user_id AND api_tokens.purpose = ?",
			model.APITokenPurposeHooks).
		Where("claude_sessions.agent_id = '' AND claude_sessions.id NOT IN (?)", pointed).
		Order("claude_sessions.user_id ASC, claude_sessions.last_event_at DESC NULLS LAST, claude_sessions.created_at DESC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list all unlinked hook rows: %w", err)
	}
	return rows, nil
}

// ListHookSubAgentRows 列出属主 hooks 用途的子代理行（agent_id 非空，票 68：
// 子代理是独立对话，单独成条，不参与主会话归并）。
func (s *Store) ListHookSubAgentRows(ctx context.Context, userID string) ([]model.ClaudeSession, error) {
	var rows []model.ClaudeSession
	err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Joins("JOIN api_tokens ON api_tokens.id = claude_sessions.api_token_id AND api_tokens.user_id = ? AND api_tokens.purpose = ?",
			userID, model.APITokenPurposeHooks).
		Where("claude_sessions.user_id = ? AND claude_sessions.agent_id <> ''", userID).
		Order("claude_sessions.last_event_at DESC NULLS LAST, claude_sessions.created_at DESC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list hook subAgent rows: %w", err)
	}
	return rows, nil
}

// GetWebRowOfLocal 取属主某本机行当前的网页行（票 68，ConversationOf 的
// 网页行来源）：按 follows_session_id 查最近创建的一行（含只读跟随行与
// 保留指向的已接管行）；没有返回 model.ErrNotFound。
func (s *Store) GetWebRowOfLocal(ctx context.Context, userID, localRowID string) (*model.ClaudeSession, error) {
	var row model.ClaudeSession
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND follows_session_id = ?", userID, localRowID).
		Order("created_at DESC, id DESC").
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("web row of local session %s does not exist: %w", localRowID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get web row of local session: %w", err)
	}
	return &row, nil
}
