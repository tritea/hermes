// Package settings 是用户设置域的业务（api.md 第 10 节）：读取与部分
// 更新属主的设置行，取值范围按 system-design 第 6 节收紧，更新写审计
// settings.updated。渠道开关（notify_email、notify_push）由通知分发
// （services/notify）在入队与发送时读用——关掉一个渠道只影响那个渠道。
//
// 依赖：model、pkg；仓储接口在本包定义，由 repository/user 实现。
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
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

// TokenReader 校验静音来源里的 Token 属于当前用户（票 P2-03）：由
// repository/apitoken.Store 实现。查不到或不属于该用户一律 ErrNotFound。
type TokenReader interface {
	GetAPITokenByID(ctx context.Context, userID, tokenID string) (*model.APIToken, error)
}

// AuditRecorder 是审计能力，由 services/audit.Recorder 实现。
type AuditRecorder interface {
	Record(ctx context.Context, entry model.AuditEntry) error
}

// Config 是构造参数，全部必填（Log 允许为 nil，用 slog.Default()）。
type Config struct {
	Clock  clock.Clock
	Users  UserStore
	Tokens TokenReader
	Audit  AuditRecorder
	Log    *slog.Logger
}

// Service 是用户设置域服务。
type Service struct {
	clock  clock.Clock
	users  UserStore
	tokens TokenReader
	audit  AuditRecorder
	log    *slog.Logger
}

// New 按配置构造服务。
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{clock: cfg.Clock, users: cfg.Users, tokens: cfg.Tokens, audit: cfg.Audit, log: cfg.Log}
}

// Get 取属主的设置行（api.md 第 10 节 GET /settings）。
func (s *Service) Get(ctx context.Context, userID string) (*model.UserSettings, error) {
	row, err := s.users.GetSettingsByUserID(ctx, userID)
	if err != nil {
		return nil, wrapNotFound(err)
	}
	return row, nil
}

// TurnNoticeIdleMinutes 读一轮结束提醒的在场阈值（票 14）：agentserver 的
// notifyTurnFinished 判定要读设置，但那是另一个域——按“接口定义在使用方”
// 的仓库惯例，由 agentserver 定义小接口、本服务实现，不让它直连仓储。
// 设置行缺失（注册即建行，缺失属异常兜底）按默认值返回；查询失败返回
// 错误，由调用方按“宁多勿漏”自行兜底。
func (s *Service) TurnNoticeIdleMinutes(ctx context.Context, userID string) (int, error) {
	row, err := s.users.GetSettingsByUserID(ctx, userID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return model.TurnNoticeIdleMinutesDefault, nil
		}
		return 0, fmt.Errorf("failed to read turn notice idle minutes: %w", err)
	}
	return row.TurnNoticeIdleMinutes, nil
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
	// 通知策略（票 P2-03）：静默时段（HH:MM，空=关闭）、静默时区、
	// 静音来源（属主自己的 API Token ID 列表）、临近超时提醒开关。
	QuietStart          *string
	QuietEnd            *string
	QuietTZ             *string
	MutedTokenIDs       *[]string
	NearTimeoutReminder *bool
	// 快捷文案模板（票 P2-04）：每个列表最多 10 条，每条 1 到 200 字。
	RejectTemplates      *[]string
	InstructionTemplates *[]string
	// 一轮结束提醒的在场阈值（票 14）：0 = 每轮都提醒，上界 1440。
	TurnNoticeIdleMinutes *int
}

// 取值范围（system-design 第 6 节“前五项用户可以在设置里调整”）。
const (
	graceMin, graceMax                   = 0, 120
	waitMin, waitMax                     = 10, 540
	followupMin, followupMax             = 0, 300
	instructionTTLMin, instructionTTLMax = 1, 720
	// 一轮结束提醒的在场阈值（票 14）：0 合法（全部提醒），上界取模型常量。
	turnNoticeIdleMin, turnNoticeIdleMax = 0, model.TurnNoticeIdleMinutesMax
	denyMessageMaxChars                  = 500
	templateMaxEntries                   = 10
	templateMaxChars                     = 200
)

// buildTemplateBlob 校验一组快捷文案模板并编码成 JSON 文本（落库前由
// 仓储加密）。条数与每条字数都不合法时一次报全；有任一问题就不产出
// patch，避免半份模板写进设置。
func buildTemplateBlob(v *[]string, field string) (*[]byte, []model.FieldIssue) {
	if v == nil {
		return nil, nil
	}
	var issues []model.FieldIssue
	if len(*v) > templateMaxEntries {
		issues = append(issues, model.FieldIssue{Field: field, Rule: "max"})
	}
	for _, item := range *v {
		n := len([]rune(item))
		switch {
		case n == 0:
			issues = append(issues, model.FieldIssue{Field: field, Rule: "required"})
		case n > templateMaxChars:
			issues = append(issues, model.FieldIssue{Field: field, Rule: "max"})
		}
	}
	if len(issues) > 0 {
		return nil, issues
	}
	raw, err := json.Marshal(*v)
	if err != nil {
		return nil, []model.FieldIssue{{Field: field, Rule: "invalid"}}
	}
	return &raw, nil
}

// Update 部分更新属主的设置行（api.md 第 10 节）：逐项校验取值范围，
// 全部合法才落库，写一条 settings.updated 审计。非法值 400
// validation_failed，details 列出字段；任何字段都不更新也 400。
func (s *Service) Update(ctx context.Context, userID string, in UpdateInput) (*model.UserSettings, error) {
	patch, issues := buildPatch(in)
	// 静音来源的归属校验（P2-03）：列表里的每个 ID 都必须是当前用户的
	// API Token；查不到或不属于该用户一律按字段错误拒绝。仓储不可用时
	// 跳过（失败即退回：设置写入不该因只读校验不可用而失败）。
	if len(issues) == 0 && patch.MutedTokenIDs != nil && s.tokens != nil {
		for _, id := range *patch.MutedTokenIDs {
			if _, err := s.tokens.GetAPITokenByID(ctx, userID, id); err != nil {
				issues = append(issues, model.FieldIssue{Field: "muted_token_ids", Rule: "not_found"})
				break
			}
		}
	}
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
	// 一轮结束提醒的在场阈值（票 14）：0 合法 = 全部提醒。票 09 的教训：
	// 拷贝（repository/user）与校验（这里）必须同步补，漏一处就是静默丢字段。
	rangeCheck(in.TurnNoticeIdleMinutes, turnNoticeIdleMin, turnNoticeIdleMax, "turn_notice_idle_minutes", &patch.TurnNoticeIdleMinutes)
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
	// 超时兜底开关（票 09）：此前 buildPatch 漏拷贝这一项，接口 200 但
	// 字段静默不落库（审批卡的“约 N 秒后自动拒绝”提示读不到真实开关）。
	if in.DenyOnTimeout != nil {
		patch.DenyOnTimeout = in.DenyOnTimeout
	}
	// 静默时段（P2-03）：空串表示关闭；非空必须是严格的 HH:MM。
	if in.QuietStart != nil {
		if *in.QuietStart != "" && !validClock(*in.QuietStart) {
			issues = append(issues, model.FieldIssue{Field: "quiet_start", Rule: "format"})
		} else {
			patch.QuietStart = in.QuietStart
		}
	}
	if in.QuietEnd != nil {
		if *in.QuietEnd != "" && !validClock(*in.QuietEnd) {
			issues = append(issues, model.FieldIssue{Field: "quiet_end", Rule: "format"})
		} else {
			patch.QuietEnd = in.QuietEnd
		}
	}
	// 静默时区：空串表示沿用默认（Asia/Shanghai）；非空必须能被加载。
	if in.QuietTZ != nil {
		if *in.QuietTZ != "" {
			if _, err := time.LoadLocation(*in.QuietTZ); err != nil {
				issues = append(issues, model.FieldIssue{Field: "quiet_tz", Rule: "format"})
			} else {
				patch.QuietTZ = in.QuietTZ
			}
		} else {
			patch.QuietTZ = in.QuietTZ
		}
	}
	// 静音来源（P2-03）：元素非空且不重复；归属校验在 Update 里做
	// （需要仓储查询，不属于纯函数 buildPatch）。
	if in.MutedTokenIDs != nil {
		seen := map[string]struct{}{}
		bad := false
		for _, id := range *in.MutedTokenIDs {
			if id == "" {
				bad = true
				break
			}
			if _, dup := seen[id]; dup {
				bad = true
				break
			}
			seen[id] = struct{}{}
		}
		if bad {
			issues = append(issues, model.FieldIssue{Field: "muted_token_ids", Rule: "invalid"})
		} else {
			patch.MutedTokenIDs = in.MutedTokenIDs
		}
	}
	if in.NearTimeoutReminder != nil {
		patch.NearTimeoutReminder = in.NearTimeoutReminder
	}
	reject, rejectIssues := buildTemplateBlob(in.RejectTemplates, "reject_templates")
	issues = append(issues, rejectIssues...)
	patch.RejectTemplates = reject
	instruction, instructionIssues := buildTemplateBlob(in.InstructionTemplates, "instruction_templates")
	issues = append(issues, instructionIssues...)
	patch.InstructionTemplates = instruction
	return patch, issues
}

// validClock 报告 s 是否是严格的 HH:MM（24 小时制）。
func validClock(s string) bool {
	if len(s) != 5 || s[2] != ':' {
		return false
	}
	hour, err := strconv.Atoi(s[:2])
	if err != nil || hour < 0 || hour > 23 {
		return false
	}
	minute, err := strconv.Atoi(s[3:])
	if err != nil || minute < 0 || minute > 59 {
		return false
	}
	return true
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
