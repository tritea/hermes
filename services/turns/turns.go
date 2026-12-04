// Package turns 是一轮工作结束域的业务（system-design 3.3 的决策树）：
// 收到 Stop 事件时按 stop_hook_active、指令队列、在电脑前与后台任务
// 分派——带指令续做、直接放行，或创建提醒并开追问窗口把这次调用多挂
// followup_seconds 秒：窗口内到达的指令直接送达并续做，窗口结束或对端
// 断开都回空回应。续做后的那次结束（stop_hook_active 为真）不再开窗口、
// 不发提醒（spike FINDINGS S5：它的语义就是“紧接在续做之后”）。
//
// 依赖方向（architecture.md 第 4 节）：ingest ──▶ turns ──▶
// instructions（原子认领）、notices（提醒创建）、session（状态改动）。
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

// SettingsReader 读属主设置：presence/followup 按用户设置（system-design
// 第 6 节范围）取。由 repository/user.Store 实现。
type SettingsReader interface {
	GetSettingsByUserID(ctx context.Context, userID string) (*model.UserSettings, error)
}

// InstructionClaimer 是排队指令的送达能力，由 services/instructions.Service
// 实现：三个送达点共用的原子认领（票 10 定义的接缝，票 11 复用）。
type InstructionClaimer interface {
	ClaimForDelivery(ctx context.Context, userID, sessionID string, via, hookEventID string) (instructions.ClaimResult, error)
}

// NoticeCreator 是提醒创建能力，由 services/notices.Service 实现。
type NoticeCreator interface {
	CreateTurnFinished(ctx context.Context, in notices.TurnFinishedInput) (*model.Notice, error)
}

// Config 是构造参数。Clock、Sessions、Notices 必填；Settings 允许为 nil
// （读不到按部署默认值兜底）；Instructions 允许为 nil（送达降级为空认领）；
// Bus 允许为 nil（订阅不到指令事件——追问窗口降级为不挂起，见 stop.go）。
type Config struct {
	Clock        clock.Clock
	Sessions     SessionStore
	Settings     SettingsReader
	Instructions InstructionClaimer
	Notices      NoticeCreator
	Bus          *realtime.Bus
	Hooks        config.HooksConfig // 部署默认值：presence/followup 的兜底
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

// presence/followup 的取值范围与部署默认值（system-design 第 6 节）：
// presence 0 到 3600 秒默认 300，followup 0 到 300 秒默认 60。
const (
	presenceMinSeconds = 0
	presenceMaxSeconds = 3600
	presenceDefSeconds = 300
	followupMinSeconds = 0
	followupMaxSeconds = 300
	followupDefSeconds = 60
)

// turnParams 是一次 Stop 使用的窗口参数。
type turnParams struct {
	presence time.Duration
	followup time.Duration
}

// paramsFor 读属主设置并按 §6 范围收紧：设置读失败按部署默认值兜底
// （失败即退回：一次上报不能因为读不到设置而失败）。
func (s *Service) paramsFor(ctx context.Context, userID string) turnParams {
	presence := clampSeconds(s.hooks.PresenceSeconds, presenceMinSeconds, presenceMaxSeconds)
	if presence == 0 {
		presence = presenceDefSeconds
	}
	followup := clampSeconds(s.hooks.FollowupSeconds, followupMinSeconds, followupMaxSeconds)
	if followup == 0 {
		followup = followupDefSeconds
	}
	params := turnParams{
		presence: time.Duration(presence) * time.Second,
		followup: time.Duration(followup) * time.Second,
	}
	if s.settings == nil {
		return params
	}
	st, err := s.settings.GetSettingsByUserID(ctx, userID)
	if err != nil || st == nil {
		return params
	}
	// 用户显式把 presence/followup 配成 0 是合法取值（关闭对应窗口），
	// 不再套默认值。
	presence = clampSeconds(st.PresenceSeconds, presenceMinSeconds, presenceMaxSeconds)
	followup = clampSeconds(st.FollowupSeconds, followupMinSeconds, followupMaxSeconds)
	return turnParams{
		presence: time.Duration(presence) * time.Second,
		followup: time.Duration(followup) * time.Second,
	}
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
