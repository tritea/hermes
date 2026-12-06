// Package hookevent 是 hook 入口记录的数据访问（GORM，system-design 1.2）。
// 入口记录是审计口径：到达时先落一行（outcome=received），处理结束后
// finalize 更新 outcome/latency；不提供删除（7 天保留期由到期清理执行）。
package hookevent

import (
	"context"
	"fmt"
	"time"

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

// FinalizeHookEvent 把一条已落库的入口记录补上最终处理结果与延迟
// （ADR-0009：Stop 在挂起前先落库，结束时更新；行不存在返回 false）。
func (s *Store) FinalizeHookEvent(ctx context.Context, rec *model.HookEvent) (bool, error) {
	result := dbtx.From(ctx, s.db).Model(&model.HookEvent{}).
		Where("id = ?", rec.ID).
		Updates(map[string]any{
			"outcome":     rec.Outcome,
			"http_status": rec.HTTPStatus,
			"latency_ms":  rec.LatencyMs,
		})
	if result.Error != nil {
		return false, fmt.Errorf("failed to finalize hook event: %w", result.Error)
	}
	return result.RowsAffected > 0, nil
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

// CountByUserAndEvent 统计属主一段时间内某事件的入口记录数（P2-01 统计
// 的轮次口径：时间范围内的 Stop 计数 ≈ 完成的轮次数，近似值——入口记录
// 超保留期整行删除，被清理的不计入）。
func (s *Store) CountByUserAndEvent(ctx context.Context, userID, event string, from, to time.Time) (int64, error) {
	var n int64
	err := dbtx.From(ctx, s.db).Model(&model.HookEvent{}).
		Where("user_id = ? AND event = ? AND created_at >= ? AND created_at <= ?", userID, event, from, to).
		Count(&n).Error
	if err != nil {
		return 0, fmt.Errorf("failed to count hook events: %w", err)
	}
	return n, nil
}
