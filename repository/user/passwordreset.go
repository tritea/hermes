package user

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// CreatePasswordReset 插入一条找回密码令牌。只存 SHA-256 散列，明文只在
// 重置链接里（api.md 第 5 节）。
func (s *Store) CreatePasswordReset(ctx context.Context, reset *model.PasswordReset) error {
	if err := dbtx.From(ctx, s.db).Create(reset).Error; err != nil {
		return fmt.Errorf("failed to create password reset: %w", err)
	}
	return nil
}

// GetPasswordResetByTokenHash 按散列取找回令牌；查不到返回 model.ErrNotFound。
// 令牌明文不落库，校验一律比对散列。
func (s *Store) GetPasswordResetByTokenHash(ctx context.Context, tokenHash string) (*model.PasswordReset, error) {
	var reset model.PasswordReset
	err := dbtx.From(ctx, s.db).Where("token_hash = ?", tokenHash).First(&reset).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("找回密码令牌不存在: %w", model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get password reset by token hash: %w", err)
	}
	return &reset, nil
}

// ConsumePasswordResetByID 一次性消费令牌：只对未消费的记录生效，
// 条件未命中返回 false（并发下已被用掉）。
func (s *Store) ConsumePasswordResetByID(ctx context.Context, userID, resetID string, now time.Time) (bool, error) {
	result := dbtx.From(ctx, s.db).Model(&model.PasswordReset{}).
		Where("id = ? AND user_id = ? AND consumed_at IS NULL", resetID, userID).
		Update("consumed_at", now)
	if err := result.Error; err != nil {
		return false, fmt.Errorf("failed to consume password reset: %w", err)
	}
	return result.RowsAffected > 0, nil
}
