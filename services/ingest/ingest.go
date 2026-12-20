// Package ingest 是事件编排的入口半边（architecture.md 第 2 节）：解码 hook
// 载荷、登记 Claude 会话、写入口记录，并返回封闭回应。工单 06 只登记与放行：
// 需要等待远程答复的路径（held）、挂起上限（shed）与排队指令的送达随
// 票 07、票 10、票 11 接入，本包的分工与返回值保持不变。
// 任何环节失败都不改变“回 200 空回应”的承诺——失败即退回，Claude Code
// 回到它本来的行为（architecture.md 第 1 节）。
package ingest

import (
	"context"
	"log/slog"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/ratelimit"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	"git.podcode.net/podcode/hermes/services"
	"git.podcode.net/podcode/hermes/services/instructions"
	"git.podcode.net/podcode/hermes/services/notices"
	"git.podcode.net/podcode/hermes/services/requests"
	"git.podcode.net/podcode/hermes/services/turns"
)

// HookReportLimitPerTokenPerMinute 是 hook 接收接口的限流阈值：
// 每个 Token 每分钟 120 次（system-design 第 4 节）。
const HookReportLimitPerTokenPerMinute = 120

// SessionStore 是会话的仓储能力，由 repository/session.Store 实现。
// 全部方法带属主条件，唯一键是 (api_token_id, session_key, agent_id)。
type SessionStore interface {
	UpsertClaudeSessionByKey(ctx context.Context, fresh *model.ClaudeSession, patch model.ClaudeSessionPatch) (*model.ClaudeSession, bool, error)
	// GetClaudeSessionByKey 按唯一键取属主的一条会话（票 68 审查第 14 条：
	// 读 prior 行判断状态/last_event_at 是否变化 → session.updated 事件）。
	// 查不到返回 model.ErrNotFound（新建路径的常态）。
	GetClaudeSessionByKey(ctx context.Context, userID, tokenID, sessionKey, agentID string) (*model.ClaudeSession, error)
}

// HookEventStore 是入口记录的仓储能力，由 repository/hookevent.Store 实现。
type HookEventStore interface {
	CreateHookEvent(ctx context.Context, rec *model.HookEvent) error
	// FinalizeHookEvent 补上最终 outcome 与延迟（ADR-0009：Stop 先落库再挂起）。
	FinalizeHookEvent(ctx context.Context, rec *model.HookEvent) (bool, error)
}

// RequestCoordinator 是请求协调能力，由 services/requests.Service 实现
// （服务方向：ingest ──▶ requests，architecture.md 第 4 节）。
// AwaitPermission 会阻塞到决策、等待窗口结束或对端断开；
// ExpireForLocalActivity 把同会话还挂着的请求标为对端已处理（S1 结论）。
type RequestCoordinator interface {
	AwaitPermission(ctx context.Context, in requests.AwaitInput) (requests.AwaitResult, error)
	ExpireForLocalActivity(ctx context.Context, userID, sessionID string)
}

// InstructionClaimer 是排队指令的送达能力，由 services/instructions.Service
// 实现（服务方向：ingest ──▶ instructions，票 10）。ClaimForPromptSubmit
// 原子认领会话排队中的指令并返回合并文本（固定说明加正文）；
// 没有排队指令时空结果。可为 nil：按“指令队列不可用”处理，回空回应。
type InstructionClaimer interface {
	ClaimForPromptSubmit(ctx context.Context, userID, sessionID, hookEventID string) (instructions.ClaimResult, error)
}

// TurnCoordinator 是一轮工作结束的编排能力，由 services/turns.Service
// 实现（服务方向：ingest ──▶ turns，票 11）。HandleStop 按 §3.3 决策树
// 分派并可把这次调用多挂一个追问窗口；可为 nil：按“编排不可用”降级，
// 登记会话后立即回空回应。
type TurnCoordinator interface {
	HandleStop(ctx context.Context, in turns.StopInput) (turns.StopResult, error)
}

// NoticeCoordinator 是提醒的创建能力，由 services/notices.Service 实现
// （服务方向：architecture.md 第 4 节 ingress ──▶ notify，票 P2-02）。
// StopFailure 与本机确认提醒都只提醒、不决策；可为 nil：按“提醒不可用”
// 降级，登记会话后立即回空回应。
type NoticeCoordinator interface {
	CreateTurnFailed(ctx context.Context, in notices.TurnFailedInput) (*model.Notice, error)
	NotifyPermissionPromptSeen(ctx context.Context, in notices.PermissionPromptSeenInput) (*model.Notice, error)
}

// FollowTrigger 是会话登记之后的只读跟随接缝（票 66 方案 E）：四个核心事件
// 在 registerSession 成功且会话行有 cwd 时调用，由装配层晚绑定到
// agentserver.AutoFollowFromHook。触发在独立协程里异步执行（ctx 带独立的
// 短超时、不随请求取消），不阻塞、不影响上报的回应；实现方不返回错误；可为
// nil（不自动跟随）。
type FollowTrigger interface {
	OnHookSessionRegistered(ctx context.Context, userID, hookTokenID, localRowID, sessionKey, cwd string)
}

// FollowTriggerFunc 把普通函数适配成 FollowTrigger；nil 安全（不做事）。
type FollowTriggerFunc func(ctx context.Context, userID, hookTokenID, localRowID, sessionKey, cwd string)

// OnHookSessionRegistered 实现 FollowTrigger；函数值为 nil 时直接返回。
func (f FollowTriggerFunc) OnHookSessionRegistered(ctx context.Context, userID, hookTokenID, localRowID, sessionKey, cwd string) {
	if f == nil {
		return
	}
	f(ctx, userID, hookTokenID, localRowID, sessionKey, cwd)
}

// Config 是构造参数。Requests 为 nil 时按“协调不可用”处理：需要等待的
// 路径也立即回空回应（失败即退回，Claude Code 回到本来的行为）。
// Instructions、Turns、Notices 同理：各自的送达、窗口与提醒降级为空回应。
// FollowTrigger 可为 nil：不自动跟随本机对话。
type Config struct {
	Clock         clock.Clock
	Sessions      SessionStore
	Events        HookEventStore
	Requests      RequestCoordinator
	Instructions  InstructionClaimer
	Turns         TurnCoordinator
	Notices       NoticeCoordinator
	FollowTrigger FollowTrigger
	// Feed 是用户事件流的写入能力（票 68 审查第 14 条）：会话新建或
	// state/last_event_at 变化时发一条 session.updated。缺省不发。
	Feed FeedAppender
	// Bus 是进程内事件总线（pkg/realtime）：Feed.Append 提交后往它发一条
	// 唤醒。缺省不发。
	Bus *realtime.Bus
	Log *slog.Logger
}

// FeedAppender 是用户事件流的写入能力，由 services/userfeed.Service 实现
// （接口定义在使用方，与 agentserver 的 FeedAppender 同形）。
type FeedAppender interface {
	Append(ctx context.Context, userID string, typ model.UserEventType, refID string, payload map[string]any) (model.UserEvent, error)
}

// Service 是 hook 接收的服务。
type Service struct {
	clock         clock.Clock
	sessions      SessionStore
	events        HookEventStore
	requests      RequestCoordinator // 可为 nil：降级为立即回空回应
	instructions  InstructionClaimer // 可为 nil：不送达排队指令
	turns         TurnCoordinator    // 可为 nil：Stop 登记后立即回空回应
	notices       NoticeCoordinator  // 可为 nil：提醒分支降级为立即回空回应
	followTrigger FollowTrigger      // 可为 nil：不自动跟随本机对话
	feed          FeedAppender       // 可为 nil：不发 session.updated
	bus           *realtime.Bus      // 可为 nil：不唤醒事件总线
	reportLimit   *ratelimit.Limiter // 每个 Token 每分钟 120 次
	log           *slog.Logger
}

// New 按配置构造服务。限流桶随服务一起创建，键按 Token 区分
// （"hook:token:<id>"，tech-patterns 4.12）。
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{
		clock:         cfg.Clock,
		sessions:      cfg.Sessions,
		events:        cfg.Events,
		requests:      cfg.Requests,
		instructions:  cfg.Instructions,
		turns:         cfg.Turns,
		notices:       cfg.Notices,
		followTrigger: cfg.FollowTrigger,
		feed:          cfg.Feed,
		bus:           cfg.Bus,
		reportLimit:   ratelimit.NewLimiter(cfg.Clock, HookReportLimitPerTokenPerMinute, time.Minute),
		log:           cfg.Log,
	}
}

// AllowReport 报告这条 Token 现在能否上报；超限返回 429 的业务错误
// （retry_after 进 meta）。
func (s *Service) AllowReport(tokenID string) error {
	ok, retryAfter := s.reportLimit.Allow("hook:token:" + tokenID)
	if ok {
		return nil
	}
	return services.RateLimited(retryAfter)
}
