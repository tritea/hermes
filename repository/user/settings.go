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
// 两组快捷文案模板先按记录加密（票 P2-04）。
func (s *Store) CreateSettings(ctx context.Context, settings *model.UserSettings) error {
	row, err := s.sealSettingsTemplates(settings)
	if err != nil {
		return err
	}
	if err := dbtx.From(ctx, s.db).Create(row).Error; err != nil {
		return fmt.Errorf("failed to create user settings: %w", err)
	}
	return nil
}

// sealSettingsTemplates 返回模板列加密后的副本；不改调用方的结构体。
// 空明文按“没有值”处理（存 SQL NULL）。
func (s *Store) sealSettingsTemplates(settings *model.UserSettings) (*model.UserSettings, error) {
	if len(settings.RejectTemplates) == 0 && len(settings.InstructionTemplates) == 0 {
		return settings, nil
	}
	if s.codec == nil {
		return nil, errors.New("repository/user 没有 codec：无法加密快捷文案模板")
	}
	reject, err := s.codec.SealUserSettingsRejectTemplates(settings.UserID, settings.RejectTemplates)
	if err != nil {
		return nil, fmt.Errorf("failed to seal reject templates: %w", err)
	}
	instruction, err := s.codec.SealUserSettingsInstructionTemplates(settings.UserID, settings.InstructionTemplates)
	if err != nil {
		return nil, fmt.Errorf("failed to seal instruction templates: %w", err)
	}
	row := *settings
	row.RejectTemplates = reject
	row.InstructionTemplates = instruction
	return &row, nil
}

// openSettingsTemplates 返回模板列解密后的副本（明文 JSON），不改调用方的
// 结构体。密文为空时保持 nil；有密文但没有 codec 时 fail closed。
func (s *Store) openSettingsTemplates(settings *model.UserSettings) (*model.UserSettings, error) {
	if len(settings.RejectTemplates) == 0 && len(settings.InstructionTemplates) == 0 {
		return settings, nil
	}
	if s.codec == nil {
		return nil, errors.New("repository/user 没有 codec：无法解密快捷文案模板")
	}
	reject, err := s.codec.OpenUserSettingsRejectTemplates(settings.UserID, settings.RejectTemplates)
	if err != nil {
		return nil, fmt.Errorf("failed to open reject templates: %w", err)
	}
	instruction, err := s.codec.OpenUserSettingsInstructionTemplates(settings.UserID, settings.InstructionTemplates)
	if err != nil {
		return nil, fmt.Errorf("failed to open instruction templates: %w", err)
	}
	row := *settings
	row.RejectTemplates = reject
	row.InstructionTemplates = instruction
	return &row, nil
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
	return s.openSettingsTemplates(&settings)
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
	if patch.QuietStart != nil {
		fields["quiet_start"] = *patch.QuietStart
	}
	if patch.QuietEnd != nil {
		fields["quiet_end"] = *patch.QuietEnd
	}
	if patch.QuietTZ != nil {
		fields["quiet_tz"] = *patch.QuietTZ
	}
	if patch.MutedTokenIDs != nil {
		raw, err := model.EncodeMutedTokenIDs(*patch.MutedTokenIDs)
		if err != nil {
			return nil, fmt.Errorf("failed to encode muted token ids: %w", err)
		}
		fields["muted_token_ids"] = raw
	}
	if patch.NearTimeoutReminder != nil {
		fields["near_timeout_reminder"] = *patch.NearTimeoutReminder
	}
	if patch.RejectTemplates != nil {
		if s.codec == nil {
			return nil, errors.New("repository/user 没有 codec：无法加密拒绝附言模板")
		}
		blob, err := s.codec.SealUserSettingsRejectTemplates(userID, *patch.RejectTemplates)
		if err != nil {
			return nil, fmt.Errorf("failed to seal reject templates: %w", err)
		}
		fields["reject_templates"] = blob
	}
	if patch.InstructionTemplates != nil {
		if s.codec == nil {
			return nil, errors.New("repository/user 没有 codec：无法加密指令模板")
		}
		blob, err := s.codec.SealUserSettingsInstructionTemplates(userID, *patch.InstructionTemplates)
		if err != nil {
			return nil, fmt.Errorf("failed to seal instruction templates: %w", err)
		}
		fields["instruction_templates"] = blob
	}
	// 一轮结束提醒的在场阈值（票 14）：漏拷贝的教训见 deny_on_timeout
	//（票 09）——新增设置字段必须同时落在 patch 结构、这里的拷贝与
	// 服务层校验三处，缺一处就是“200 但静默不落库”。
	if patch.TurnNoticeIdleMinutes != nil {
		fields["turn_notice_idle_minutes"] = *patch.TurnNoticeIdleMinutes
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
