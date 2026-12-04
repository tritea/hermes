// Package audit 是审计日志的数据访问（GORM）。只提供追加写入，
// 查询接口随管理员工单接入（api.md 第 11 节）。
package audit

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// Store 是审计日志的仓储实现。
type Store struct {
	db *gorm.DB
}

// NewStore 返回审计仓储实现。
func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

// Create 追加一条审计记录。审计是只追加的数据：不提供更新与删除。
func (s *Store) Create(ctx context.Context, entry *model.AuditEntry) error {
	if err := dbtx.From(ctx, s.db).Create(entry).Error; err != nil {
		return fmt.Errorf("failed to create audit entry: %w", err)
	}
	return nil
}

// List 分页取审计记录，按时间倒序；action 非空时按动作过滤
// （api.md 第 11 节 GET /admin/audit）。管理接口只渲染元数据列，
// meta 列在这里照常读出，由服务层裁掉——任何包含 meta 的视图都
// 不允许离开服务层（ADR-0005：管理员只看元数据）。
func (s *Store) List(ctx context.Context, action string, page, limit int) ([]model.AuditEntry, int64, error) {
	query := dbtx.From(ctx, s.db).Model(&model.AuditEntry{})
	if action != "" {
		query = query.Where("action = ?", action)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("failed to count audit entries: %w", err)
	}
	var rows []model.AuditEntry
	offset := (page - 1) * limit
	if err := query.Order("created_at DESC").Offset(offset).Limit(limit).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("failed to list audit entries: %w", err)
	}
	return rows, total, nil
}
