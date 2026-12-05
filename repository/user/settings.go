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

// CreateSettings 插入用户设置行。user_id 是主键，随用户在同一事务里创建。
func (s *Store) CreateSettings(ctx context.Context, settings *model.UserSettings) error {
	if err := dbtx.From(ctx, s.db).Create(settings).Error; err != nil {
		return fmt.Errorf("failed to create user settings: %w", err)
	}
	return nil
}

// GetSettingsByUserID 取用户设置；没有返回 model.ErrNotFound。
func (s *Store) GetSettingsByUserID(ctx context.Context, userID string) (*model.UserSettings, error) {
	var settings model.UserSettings
	err := dbtx.From(ctx, s.db).Where("user_id = ?", userID).First(&settings).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("用户 %s 没有设置记录: %w", userID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get user settings: %w", err)
	}
	return &settings, nil
}

// UpdateSettings 按非 nil 字段更新属主的设置行，写 updated_at，返回
// 更新后的完整行。属主没有设置行时返回 model.ErrNotFound。
func (s *Store) UpdateSettings(ctx context.Context, userID string, patch model.SettingsPatch, now time.Time) (*model.UserSettings, error) {
	fields := map[string]any{}
	if patch.NotifyEmail != nil {
		fields["notify_email"] = *patch.NotifyEmail
	}
	if patch.NotifyPush != nil {
		fields["notify_push"] = *patch.NotifyPush
	}
	if patch.NotifyHourlyCap != nil {
		fields["notify_hourly_cap"] = *patch.NotifyHourlyCap
	}
	if patch.GraceSeconds != nil {
		fields["grace_seconds"] = *patch.GraceSeconds
	}
	if patch.WaitSeconds != nil {
		fields["wait_seconds"] = *patch.WaitSeconds
	}
	if patch.FollowupSeconds != nil {
		fields["followup_seconds"] = *patch.FollowupSeconds
	}
	if patch.DenyOnTimeout != nil {
		fields["deny_on_timeout"] = *patch.DenyOnTimeout
	}
	if patch.DenyMessage != nil {
		fields["deny_message"] = *patch.DenyMessage
	}
	if patch.InstructionTTLHours != nil {
		fields["instruction_ttl_hours"] = *patch.InstructionTTLHours
	}
	if patch.Locale != nil {
		fields["locale"] = *patch.Locale
	}
	fields["updated_at"] = now
	result := dbtx.From(ctx, s.db).
		Model(&model.UserSettings{}).
		Where("user_id = ?", userID).
		Updates(fields)
	if err := result.Error; err != nil {
		return nil, fmt.Errorf("failed to update user settings: %w", err)
	}
	if result.RowsAffected == 0 {
		return nil, fmt.Errorf("用户 %s 没有设置记录: %w", userID, model.ErrNotFound)
	}
	return s.GetSettingsByUserID(ctx, userID)
}
