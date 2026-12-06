// Package turns 是一轮工作结束域的业务（ADR-0007 的落点）：收到 Stop
// 事件时按 stop_hook_active、指令队列与 Token 值守开关分派——带指令续做、
// 直接放行，或创建提醒并把这次调用挂起最多 stop_hold_seconds 秒：期间
// 到达的指令直接送达并续做，到点返回空回应并把提醒标为“等待已结束”，
// 对端断开则取消待发通知。值守关闭时不建提醒、不发通知。续做后的那次
// 结束（stop_hook_active 为真）不再挂起、不发提醒（spike FINDINGS S5：
// 它的语义就是“紧接在续做之后”）。
//
// 依赖方向（architecture.md 第 4 节）：ingest ──▶ turns ──▶
// instructions（原子认领）、notices（提醒与通知）、session（状态改动）。
// 仓储接口在本包定义，由 repository 实现；本包不接触 *gorm.DB。
package turns

import (
	"context"
	"log/slog"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/config"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	"git.podcode.net/podcode/hermes/services/instructions"
	"git.podcode.net/podcode/hermes/services/notices"
)

// SessionStore 是会话行的改动能力，由 repository/session.Store 实现。
// 改动复用 UpsertClaudeSessionByKey：HandleStop 拿到的就是登记后的会话行，
// 唯一键齐全，patch 按唯一键翻译成 UPDATE。
type SessionStore interface {
	UpsertClaudeSessionByKey(ctx context.Context, fresh *model.ClaudeSession, patch model.ClaudeSessionPatch) (*model.ClaudeSession, bool, error)
}

// SettingsReader 读属主设置：通知宽限按用户设置取（ADR-0007 后
// presence/followup 不再参与 Stop 判定）。由 repository/user.Store 实现。
type SettingsReader interface {
	GetSettingsByUserID(ctx context.Context, userID string) (*model.UserSettings, error)
}

// InstructionClaimer 是排队指令的送达能力，由 services/instructions.Service
// 实现：三个送达点共用的原子认领（票 10 定义的接缝，票 11 复用）。
type InstructionClaimer interface {
	ClaimForDelivery(ctx context.Context, userID, sessionID string, via, hookEventID string) (instructions.ClaimResult, error)
}

// NoticeCreator 是提醒与通知的协调能力，由 services/notices.Service 实现：
// 创建提醒（同时按 not_before 入队通知）、挂起到点时标记提醒、续做或
// 断开时取消待发通知。
type NoticeCreator interface {
	CreateTurnFinished(ctx context.Context, in notices.TurnFinishedInput) (*model.Notice, error)
	MarkHoldEnded(ctx context.Context, userID, noticeID string) error
	CancelNotification(ctx context.Context, userID, noticeID, reason string) error
}

// Config 是构造参数。Clock、Sessions、Notices 必填；Settings 允许为 nil
// （读不到按部署默认值兜底）；Instructions 允许为 nil（送达降级为空认领）；
// Bus 允许为 nil（订阅不到指令事件——挂起只能等到点，见 stop.go）。
type Config struct {
	Clock        clock.Clock
	Sessions     SessionStore
	Settings     SettingsReader
	Instructions InstructionClaimer
	Notices      NoticeCreator
	Bus          *realtime.Bus
	Hooks        config.HooksConfig // 部署默认值：通知宽限的兜底
	Log          *slog.Logger
}

// Service 是一轮工作结束域服务。
type Service struct {
	clock        clock.Clock
	sessions     SessionStore
	settings     SettingsReader
	instructions InstructionClaimer
	notices      NoticeCreator
	bus          *realtime.Bus
	hooks        config.HooksConfig
	log          *slog.Logger
}

// New 按配置构造服务。
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{
		clock:        cfg.Clock,
		sessions:     cfg.Sessions,
		settings:     cfg.Settings,
		instructions: cfg.Instructions,
		notices:      cfg.Notices,
		bus:          cfg.Bus,
		hooks:        cfg.Hooks,
		log:          cfg.Log,
	}
}

// 通知宽限的取值范围（与 services/requests 的 grace_seconds 同一口径，
// system-design 第 6 节）：0 到 120 秒。
const (
	graceMinSeconds = 0
	graceMaxSeconds = 120
)

// stopParams 是一次 Stop 挂起使用的参数：通知在宽限后才发出，挂起时长
// 来自 Token 策略（StopInput.Policy.StopHoldSeconds）。
type stopParams struct {
	grace time.Duration
}

// stopParamsFor 读属主设置并按 §6 范围收紧宽限：设置读失败按部署默认值
// 兜底（失败即退回：一次上报不能因为读不到设置而失败）。宽限为 0 是
// 合法取值（值守模式下立即发通知）。
func (s *Service) stopParamsFor(ctx context.Context, userID string) stopParams {
	grace := clampSeconds(s.hooks.GraceSeconds, graceMinSeconds, graceMaxSeconds)
	if s.settings == nil {
		return stopParams{grace: time.Duration(grace) * time.Second}
	}
	st, err := s.settings.GetSettingsByUserID(ctx, userID)
	if err != nil || st == nil {
		return stopParams{grace: time.Duration(grace) * time.Second}
	}
	grace = clampSeconds(st.GraceSeconds, graceMinSeconds, graceMaxSeconds)
	return stopParams{grace: time.Duration(grace) * time.Second}
}

// clampSeconds 把秒数按 [min,max] 收紧。
func clampSeconds(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}
