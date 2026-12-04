// Package push 是浏览器推送订阅的数据访问（GORM，system-design 1.3
// push_subscriptions）。endpoint 全局唯一：同 endpoint 重复登记按更新
// 处理（换密钥、复活禁用行）；别人的 endpoint 拒绝。
package push

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// ErrEndpointTaken 是 endpoint 已被其它用户登记的错误：
// transports 映射成 409 conflict（api.md 第 2 节）。
var ErrEndpointTaken = errors.New("push: endpoint 已被其它用户登记")

// Store 是推送订阅的仓储实现。
type Store struct {
	db *gorm.DB
}

// NewStore 返回仓储实现。
func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

// UpsertSubscription 登记一条订阅：endpoint 已属于该用户时更新密钥并
// 复活禁用行；属于其它用户时返回 ErrEndpointTaken。新建时回填 ID 与
// CreatedAt。
func (s *Store) UpsertSubscription(ctx context.Context, sub *model.PushSubscription) (bool, error) {
	handle := dbtx.From(ctx, s.db)
	var existing model.PushSubscription
	err := handle.Where("endpoint = ?", sub.Endpoint).First(&existing).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		if err := handle.Create(sub).Error; err != nil {
			return false, fmt.Errorf("failed to create push subscription: %w", err)
		}
		return true, nil
	case err != nil:
		return false, fmt.Errorf("failed to look up push subscription: %w", err)
	}
	if existing.UserID != sub.UserID {
		return false, ErrEndpointTaken
	}
	updates := map[string]any{
		"p256dh":      sub.P256DH,
		"auth":        sub.Auth,
		"disabled_at": nil,
	}
	if err := handle.Model(&model.PushSubscription{}).
		Where("id = ?", existing.ID).
		Updates(updates).Error; err != nil {
		return false, fmt.Errorf("failed to update push subscription: %w", err)
	}
	sub.ID = existing.ID
	sub.CreatedAt = existing.CreatedAt
	return false, nil
}

// DeleteSubscription 删除属主的一条订阅：不存在或不属于该用户都不算错，
// 恒返回 0 行受影响（幂等，不泄露是否存在——api.md 第 2 节）。
func (s *Store) DeleteSubscription(ctx context.Context, userID, endpoint string) (int64, error) {
	result := dbtx.From(ctx, s.db).
		Where("user_id = ? AND endpoint = ?", userID, endpoint).
		Delete(&model.PushSubscription{})
	if err := result.Error; err != nil {
		return 0, fmt.Errorf("failed to delete push subscription: %w", err)
	}
	return result.RowsAffected, nil
}

// ListActiveSubscriptions 取属主所有未禁用的订阅，供分发器发推送。
func (s *Store) ListActiveSubscriptions(ctx context.Context, userID string) ([]model.PushSubscription, error) {
	var rows []model.PushSubscription
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND disabled_at IS NULL", userID).
		Order("created_at ASC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list active push subscriptions: %w", err)
	}
	return rows, nil
}

// DisableSubscription 按 endpoint 把订阅标为禁用（推送端 404/410 后，
// 分发器据此把它退出发送名单）。幂等。
func (s *Store) DisableSubscription(ctx context.Context, endpoint string, at time.Time) error {
	result := s.db.Model(&model.PushSubscription{}).
		Where("endpoint = ? AND disabled_at IS NULL", endpoint).
		Update("disabled_at", at)
	if err := result.Error; err != nil {
		return fmt.Errorf("failed to disable push subscription: %w", err)
	}
	return nil
}
