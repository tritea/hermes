// Package hookevent 是 hook 入口记录的数据访问（GORM，system-design 1.2）。
// 只追加：入口记录是审计口径，不提供更新与删除（7 天保留期由到期清理执行）。
package hookevent

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// Store 是 hook 入口记录的仓储实现。
type Store struct {
	db *gorm.DB
}

// NewStore 返回仓储实现。db 由装配层传入。
func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

// CreateHookEvent 追加一条入口记录。
func (s *Store) CreateHookEvent(ctx context.Context, rec *model.HookEvent) error {
	if err := dbtx.From(ctx, s.db).Create(rec).Error; err != nil {
		return fmt.Errorf("failed to create hook event: %w", err)
	}
	return nil
}

// ListBySession 分页取属主一个会话的入口记录，新到旧（api.md 第 8 节
// GET /sessions/{id}/events 的事件时间线）。入口记录本来就只有元数据：
// 事件名、处理结果、HTTP 状态、延迟与请求 ID，不含载荷内容。
func (s *Store) ListBySession(ctx context.Context, userID, sessionID string, page, limit int) ([]model.HookEvent, int64, error) {
	query := dbtx.From(ctx, s.db).Model(&model.HookEvent{}).
		Where("user_id = ? AND claude_session_id = ?", userID, sessionID)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("failed to count hook events: %w", err)
	}
	var rows []model.HookEvent
	offset := (page - 1) * limit
	err := query.Order("created_at DESC, id DESC").Offset(offset).Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list hook events: %w", err)
	}
	return rows, total, nil
}
