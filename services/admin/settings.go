// settings.go：系统设置与审计查询（api.md 第 11 节）：注册开关的读写与
// 审计列表的元数据视图，加上重置邮件的触发。
package admin

import (
	"context"
	"errors"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/services"
)

// SystemSettingsView 是 GET /admin/settings 的回应（api.md 第 11 节）。
type SystemSettingsView struct {
	RegistrationMode string `json:"registration_mode"`
}

// GetSettings 读系统设置（api.md 第 11 节 GET /admin/settings）：
// 没有播种行时按 closed 兜底（注册开关宁可多关不可多开）。
func (s *Service) GetSettings(ctx context.Context) (*SystemSettingsView, error) {
	row, err := s.admins.GetSystemSetting(ctx, model.SystemSettingKeyRegistrationMode)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return &SystemSettingsView{RegistrationMode: model.RegistrationModeClosed}, nil
		}
		return nil, err
	}
	if row == nil {
		return &SystemSettingsView{RegistrationMode: model.RegistrationModeClosed}, nil
	}
	return &SystemSettingsView{RegistrationMode: model.RegistrationModeOf(row.Value)}, nil
}

// SetSettingsInput 是 PATCH /admin/settings 的请求体。
type SetSettingsInput struct {
	RegistrationMode string
}

// SetSettings 更新注册开关（api.md 第 11 节 PATCH /admin/settings）：
// v1 只接受 open 与 closed（invite 保留不可设，api.md 第 11 节），落库
// 后写一条 admin.registration_mode_changed 审计。切换立即生效：注册
// 入口每次读设置行（services/account 的 RegistrationGate）。
func (s *Service) SetSettings(ctx context.Context, operatorID string, in SetSettingsInput) (*SystemSettingsView, error) {
	if !model.IsSettableRegistrationMode(in.RegistrationMode) {
		issues := []model.FieldIssue{{Field: "registration_mode", Rule: "oneof"}}
		return nil, services.ValidationError(issues)
	}
	now := s.clock.Now()
	setting := &model.SystemSetting{
		Key:       model.SystemSettingKeyRegistrationMode,
		Value:     map[string]any{"mode": in.RegistrationMode},
		UpdatedAt: now,
		UpdatedBy: operatorID,
	}
	if err := s.admins.UpsertSystemSetting(ctx, setting); err != nil {
		return nil, err
	}
	entry := model.AuditEntry{
		ID:         newAuditID(),
		UserID:     operatorID,
		IP:         contextx.IP(ctx),
		Action:     model.AuditAdminRegistrationModeChanged,
		TargetType: model.AuditTargetSystemSetting,
		TargetID:   model.SystemSettingKeyRegistrationMode,
		Meta:       map[string]any{"registration_mode": in.RegistrationMode},
		CreatedAt:  now,
	}
	if err := s.audit.Record(ctx, entry); err != nil {
		s.log.Warn("failed to record registration mode audit", "err", err)
	}
	return &SystemSettingsView{RegistrationMode: in.RegistrationMode}, nil
}

// RegistrationOpen 是注册闸门（services/account 的 RegistrationGate）：
// 注册开关读设置行，invite 与没有播种行都按 closed。
func (s *Service) RegistrationOpen(ctx context.Context) (bool, error) {
	row, err := s.admins.GetSystemSetting(ctx, model.SystemSettingKeyRegistrationMode)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	if row == nil {
		return false, nil
	}
	return model.RegistrationModeOf(row.Value) == model.RegistrationModeOpen, nil
}
