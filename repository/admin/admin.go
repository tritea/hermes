// Package admin 是管理端的数据访问（GORM，api.md 第 11 节）：带过滤与
// 分页的用户列表、全站汇总统计、系统设置的读写。属主级的数据操作
// （改状态、吊销登录与 Token、 abandon 请求）不在这里——它们各自已有
// 带属主条件的仓储方法，管理服务直接复用（不重复造数据访问）。
// 本包只有读全局口径的查询与设置写入。
package admin

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// Store 是管理端仓储实现。db 是默认连接；事务经由 context 传播
// （pkg/dbtx），本包不自己开启事务。
type Store struct {
	db *gorm.DB
}

// NewStore 返回仓储实现。db 由装配层传入。
func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

// userViewRow 是用户视图的扫描行：MAX(created_at) 在 SQLite 驱动上
// 回来是文本、PostgreSQL 上是时间——统一按可空字符串读，转成时间指针。
type userViewRow struct {
	ID             string    `gorm:"column:id"`
	Email          string    `gorm:"column:email"`
	Role           string    `gorm:"column:role"`
	Status         string    `gorm:"column:status"`
	CreatedAt      time.Time `gorm:"column:created_at"`
	QuotaMaxTokens *int      `gorm:"column:quota_max_tokens"`
	QuotaMaxHolds  *int      `gorm:"column:quota_max_holds"`
	LastLoginRaw   *string   `gorm:"column:last_login_at"`
}

// userViewColumns 是视图查询的 SELECT 列。
const userViewColumns = "users.id, users.email, users.role, users.status, users.created_at, " +
	"users.quota_max_tokens, users.quota_max_holds, " +
	"(SELECT MAX(ls.created_at) FROM login_sessions ls WHERE ls.user_id = users.id) AS last_login_at"

// view 扫描行转视图：last_login_at 按 RFC3339 解析（GORM 落库的形态），
// 解析不出就当没有登录过（NULL）。
func (r userViewRow) view() model.AdminUserView {
	v := model.AdminUserView{
		ID:             r.ID,
		Email:          r.Email,
		Role:           r.Role,
		Status:         r.Status,
		CreatedAt:      r.CreatedAt,
		QuotaMaxTokens: r.QuotaMaxTokens,
		QuotaMaxHolds:  r.QuotaMaxHolds,
	}
	if r.LastLoginRaw != nil {
		if at, err := time.Parse(time.RFC3339Nano, *r.LastLoginRaw); err == nil {
			v.LastLoginAt = &at
		}
	}
	return v
}

// ListUserViews 分页取用户视图：users 行加上最近一次登录时间
// （login_sessions 里最大 created_at；从没登录过就是 NULL）。
// 按创建时间倒序，新的用户在前。
func (s *Store) ListUserViews(ctx context.Context, f model.AdminUserFilter) ([]model.AdminUserView, int64, error) {
	query := dbtx.From(ctx, s.db).Table("users").Select(userViewColumns)
	if f.Q != "" {
		query = query.Where("users.email LIKE ?", "%"+f.Q+"%")
	}
	if f.Status != "" {
		query = query.Where("users.status = ?", f.Status)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("failed to count users: %w", err)
	}
	var rows []userViewRow
	offset := (f.Page - 1) * f.Limit
	err := query.Order("users.created_at DESC").Offset(offset).Limit(f.Limit).Scan(&rows).Error
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list user views: %w", err)
	}
	views := make([]model.AdminUserView, 0, len(rows))
	for i := range rows {
		views = append(views, rows[i].view())
	}
	return views, total, nil
}

// GetUserView 取一个用户的视图；查不到返回 model.ErrNotFound。
func (s *Store) GetUserView(ctx context.Context, userID string) (*model.AdminUserView, error) {
	var row userViewRow
	err := dbtx.From(ctx, s.db).Table("users").
		Select(userViewColumns).
		Where("users.id = ?", userID).
		Scan(&row).Error
	if err != nil {
		return nil, fmt.Errorf("failed to get user view: %w", err)
	}
	if row.ID == "" {
		return nil, fmt.Errorf("user %s 不存在: %w", userID, model.ErrNotFound)
	}
	view := row.view()
	return &view, nil
}

// GetStats 汇总统计（api.md 第 11 节 GET /admin/stats）：用户数、
// 请求数、当前挂起数（pending 的请求行数）。
func (s *Store) GetStats(ctx context.Context) (model.AdminStats, error) {
	var stats model.AdminStats
	if err := dbtx.From(ctx, s.db).Model(&model.User{}).Count(&stats.TotalUsers).Error; err != nil {
		return stats, fmt.Errorf("failed to count users: %w", err)
	}
	if err := dbtx.From(ctx, s.db).Model(&model.Request{}).Count(&stats.TotalRequests).Error; err != nil {
		return stats, fmt.Errorf("failed to count requests: %w", err)
	}
	if err := dbtx.From(ctx, s.db).Model(&model.Request{}).
		Where("status = ?", model.RequestStatusPending).
		Count(&stats.PendingHolds).Error; err != nil {
		return stats, fmt.Errorf("failed to count pending holds: %w", err)
	}
	return stats, nil
}

// GetSystemSetting 取一条系统设置；没有时返回 model.ErrNotFound。
func (s *Store) GetSystemSetting(ctx context.Context, key string) (*model.SystemSetting, error) {
	var row model.SystemSetting
	err := dbtx.From(ctx, s.db).Where("key = ?", key).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("system setting %s 不存在: %w", key, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get system setting: %w", err)
	}
	return &row, nil
}

// UpsertSystemSetting 写入或更新一条系统设置：key 是主键，重复写覆盖。
func (s *Store) UpsertSystemSetting(ctx context.Context, setting *model.SystemSetting) error {
	if err := dbtx.From(ctx, s.db).Save(setting).Error; err != nil {
		return fmt.Errorf("failed to upsert system setting: %w", err)
	}
	return nil
}

// EnsureSystemSetting 首次启动播种设置的初始值：已存在就不动
// （管理员的后续改动不被配置覆盖）。updated_by 为空表示系统播种。
func (s *Store) EnsureSystemSetting(ctx context.Context, key string, value map[string]any, now time.Time) error {
	setting := &model.SystemSetting{Key: key, Value: value, UpdatedAt: now, CreatedAt: now}
	result := dbtx.From(ctx, s.db).
		Where("key = ?", key).
		FirstOrCreate(setting)
	if err := result.Error; err != nil {
		return fmt.Errorf("failed to ensure system setting: %w", err)
	}
	return nil
}
