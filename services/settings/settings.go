// Package settings 是用户设置域的业务（api.md 第 10 节）：读取与部分
// 更新属主的设置行，取值范围按 system-design 第 6 节收紧，更新写审计
// settings.updated。渠道开关（notify_email、notify_push）由通知分发
// （services/notify）在入队与发送时读用——关掉一个渠道只影响那个渠道。
//
// 依赖：model、pkg；仓储接口在本包定义，由 repository/user 实现。
package settings

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/services"
)

// UserStore 是用户设置行的读写能力，由 repository/user.Store 实现。
type UserStore interface {
	GetSettingsByUserID(ctx context.Context, userID string) (*model.UserSettings, error)
	UpdateSettings(ctx context.Context, userID string, patch model.SettingsPatch, now time.Time) (*model.UserSettings, error)
}

// AuditRecorder 是审计能力，由 services/audit.Recorder 实现。
type AuditRecorder interface {
	Record(ctx context.Context, entry model.AuditEntry) error
}

// Config 是构造参数，全部必填（Log 允许为 nil，用 slog.Default()）。
type Config struct {
	Clock clock.Clock
	Users UserStore
	Audit AuditRecorder
	Log   *slog.Logger
}

// Service 是用户设置域服务。
type Service struct {
	clock clock.Clock
	users UserStore
	audit AuditRecorder
	log   *slog.Logger
}

// New 按配置构造服务。
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{clock: cfg.Clock, users: cfg.Users, audit: cfg.Audit, log: cfg.Log}
}

// Get 取属主的设置行（api.md 第 10 节 GET /settings）。
func (s *Service) Get(ctx context.Context, userID string) (*model.UserSettings, error) {
	row, err := s.users.GetSettingsByUserID(ctx, userID)
	if err != nil {
		return nil, wrapNotFound(err)
	}
	return row, nil
}

// UpdateInput 是部分更新：非 nil 字段生效（api.md 第 10 节 PATCH /settings）。
type UpdateInput struct {
	NotifyEmail     *bool
	NotifyPush      *bool
	NotifyHourlyCap *int
	GraceSeconds    *int
	WaitSeconds     *int
	// PresenceSeconds 已随 ADR-0007 移除：传入任何值都按 validation_failed
	// 拒绝，而不是静默忽略（前端旧版本仍可能提交它）。
	PresenceSeconds     *int
	FollowupSeconds     *int
	DenyOnTimeout       *bool
	DenyMessage         *string
	InstructionTTLHours *int
	Locale              *string
}

// 取值范围（system-design 第 6 节“前五项用户可以在设置里调整”）。
const (
	graceMin, graceMax                   = 0, 120
	waitMin, waitMax                     = 10, 540
	followupMin, followupMax             = 0, 300
	instructionTTLMin, instructionTTLMax = 1, 720
	denyMessageMaxChars                  = 500
)

// Update 部分更新属主的设置行（api.md 第 10 节）：逐项校验取值范围，
// 全部合法才落库，写一条 settings.updated 审计。非法值 400
// validation_failed，details 列出字段；任何字段都不更新也 400。
func (s *Service) Update(ctx context.Context, userID string, in UpdateInput) (*model.UserSettings, error) {
	patch, issues := buildPatch(in)
	if len(issues) > 0 {
		return nil, services.ValidationError(issues)
	}
	if patch.IsEmpty() {
		return nil, services.ValidationError([]model.FieldIssue{{Field: "settings", Rule: "required"}})
	}
	now := s.clock.Now()
	row, err := s.users.UpdateSettings(ctx, userID, patch, now)
	if err != nil {
		return nil, wrapNotFound(err)
	}
	s.recordAudit(ctx, userID, patch)
	return row, nil
}

// buildPatch 把输入收敛成 patch 并逐项校验范围：只收集非 nil 字段的问题，
// 全部非法字段一次性报出（400 的 details 完整）。
func buildPatch(in UpdateInput) (model.SettingsPatch, []model.FieldIssue) {
	var patch model.SettingsPatch
	var issues []model.FieldIssue
	rangeCheck := func(v *int, min, max int, field string, dst **int) {
		if v == nil {
			return
		}
		if *v < min || *v > max {
			issues = append(issues, model.FieldIssue{Field: field, Rule: "range"})
			return
		}
		*dst = v
	}
	rangeCheck(in.NotifyHourlyCap, model.NotifyHourlyCapMin, model.NotifyHourlyCapMax, "notify_hourly_cap", &patch.NotifyHourlyCap)
	rangeCheck(in.GraceSeconds, graceMin, graceMax, "grace_seconds", &patch.GraceSeconds)
	rangeCheck(in.WaitSeconds, waitMin, waitMax, "wait_seconds", &patch.WaitSeconds)
	rangeCheck(in.FollowupSeconds, followupMin, followupMax, "followup_seconds", &patch.FollowupSeconds)
	rangeCheck(in.InstructionTTLHours, instructionTTLMin, instructionTTLMax, "instruction_ttl_hours", &patch.InstructionTTLHours)
	// ADR-0007：presence_seconds 已移除，传入即报字段错误。
	if in.PresenceSeconds != nil {
		issues = append(issues, model.FieldIssue{Field: "presence_seconds", Rule: "removed"})
	}
	if in.DenyMessage != nil {
		if len([]rune(*in.DenyMessage)) > denyMessageMaxChars {
			issues = append(issues, model.FieldIssue{Field: "deny_message", Rule: "max"})
		} else {
			patch.DenyMessage = in.DenyMessage
		}
	}
	if in.Locale != nil {
		switch *in.Locale {
		case "zh-CN", "en-US":
			patch.Locale = in.Locale
		default:
			issues = append(issues, model.FieldIssue{Field: "locale", Rule: "oneof"})
		}
	}
	if in.NotifyEmail != nil {
		patch.NotifyEmail = in.NotifyEmail
	}
	if in.NotifyPush != nil {
		patch.NotifyPush = in.NotifyPush
	}
	return patch, issues
}

// recordAudit 写一条 settings.updated 审计：操作者是用户自己，
// meta 列出本次更新的字段名。
func (s *Service) recordAudit(ctx context.Context, userID string, patch model.SettingsPatch) {
	if s.audit == nil {
		return
	}
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	entry := model.AuditEntry{
		ID:         id.String(),
		UserID:     userID,
		IP:         contextx.IP(ctx),
		Action:     model.AuditSettingsUpdated,
		TargetType: model.AuditTargetUser,
		TargetID:   userID,
		Meta:       map[string]any{"fields": patch.ChangedFields()},
		CreatedAt:  s.clock.Now(),
	}
	if err := s.audit.Record(ctx, entry); err != nil {
		s.log.Warn("failed to record settings audit", "err", err)
	}
}
