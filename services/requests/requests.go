// Package requests 是请求协调（architecture.md 第 2 节“请求协调”）：
// 请求的状态机、等待窗口、决策的接受与分发。挂起的调用在这里阻塞到
// 决策到达、等待窗口结束或对端断开（architecture.md 第 5 节两条主流程）。
//
// 依赖：model、pkg（含 pkg/realtime 总线）；仓储接口在本包定义，
// 由 repository/request 实现。服务方向：ingest ──▶ requests（票 07），
// transports 的决策接口也调进本包。
package requests

import (
	"context"

	"log/slog"
	"sync"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/config"
	"git.podcode.net/podcode/hermes/pkg/realtime"
)

// 等待参数的取值范围（system-design 第 6 节）。用户设置的取值按这个
// 范围收紧（防御性：设置写入侧的校验随设置工单），部署默认值来自配置。
const (
	GraceMinSeconds = 0
	GraceMaxSeconds = 120
	WaitMinSeconds  = 10
	WaitMaxSeconds  = 540

	// 临近超时提醒（P2-03）：等待窗口至少 2 分钟才值得补一条，
	// 提醒在窗口结束前 60 秒发出。
	nearTimeoutMinWaitSeconds = 120
	nearTimeoutLeadSeconds    = 60
)

// RequestStore 是请求的仓储能力，由 repository/request.Store 实现。
// 全部方法带属主条件；状态转换是带条件的 UPDATE（先到先得）。
type RequestStore interface {
	CreateRequest(ctx context.Context, req *model.Request) error
	GetRequestByID(ctx context.Context, userID, requestID string) (*model.Request, error)
	TransitionRequest(ctx context.Context, userID, requestID, fromStatus string, patch model.RequestPatch) (bool, error)
	ExpirePendingBySession(ctx context.Context, userID, sessionID, toStatus string) ([]string, error)
	AbandonAllPending(ctx context.Context, at time.Time) (int64, error)
	AbandonPendingOfUser(ctx context.Context, userID string, at time.Time) ([]string, error)
	AbandonStalePending(ctx context.Context, at time.Time, olderThan time.Duration) (int64, error)
	ListRequestViewsByUser(ctx context.Context, userID string, onlyPending bool, page, limit int) ([]model.RequestView, int64, error)
	GetRequestViewByID(ctx context.Context, userID, requestID string) (*model.RequestView, error)
	ListRequestHistory(ctx context.Context, userID string, f model.RequestFilter, page, limit int) ([]model.RequestHistoryRow, int64, error)
	ListHistoryRows(ctx context.Context, userID string, f model.RequestFilter, limit int) ([]model.RequestHistoryRow, error)
}

// SettingsReader 读属主设置：等待参数按用户设置（§6 范围）取，
// 超时拒绝的开关与预设附言也来自设置。由 repository/user.Store 实现。
type SettingsReader interface {
	GetSettingsByUserID(ctx context.Context, userID string) (*model.UserSettings, error)
}

// QuotaReader 读属主的额度覆盖（users.quota_max_holds）：管理员为单个
// 用户下调的挂起上限（api.md 第 11 节 quota 接口）。由 repository/user.Store
// 实现；nil 表示不读覆盖，一律用部署默认值。
type QuotaReader interface {
	GetUserByID(ctx context.Context, userID string) (*model.User, error)
}

// NotificationEnqueuer 是通知出站表的入队能力（票 13）：请求创建时
// 写出站行，not_before = grace_until；等待窗口较长时另入一条临近超时
// 提醒（P2-03）。由 services/notify.Service 实现。
type NotificationEnqueuer interface {
	EnqueueRequestNotification(ctx context.Context, userID, requestID string, notBefore time.Time) error
	EnqueueNearTimeoutNotification(ctx context.Context, userID, requestID string, notBefore time.Time) error
}

// FeedAppender 是用户事件流的写入能力，由 services/userfeed.Service 实现
// （接口与 notices/instructions 的同名接口一致）。nil 时不写事件流：
// 长轮询收不到请求事件，收件箱退化为挂载时全量拉取。
type FeedAppender interface {
	Append(ctx context.Context, userID string, typ model.UserEventType, refID string, payload map[string]any) (model.UserEvent, error)
}

// TurnCounter 读属主一段时间内某入口事件的计数。由 repository/hookevent
// 实现；nil 时统计的轮次计 0——统计页如实标注近似口径，缺计数器只是
// 这一项恒为 0，不是错误。
type TurnCounter interface {
	CountByUserAndEvent(ctx context.Context, userID, event string, from, to time.Time) (int64, error)
}

// Config 是构造参数，全部必填（Log、Notifications、Feed 与 Users 允许为
// nil：Notifications 为 nil 时不写出站行；Feed 为 nil 时不写事件流；
// Users 为 nil 时不读每用户额度覆盖；Turns 为 nil 时统计轮次计 0）。
type Config struct {
	Clock         clock.Clock
	Store         RequestStore
	Settings      SettingsReader
	Users         QuotaReader // 每用户挂起上限的覆盖（管理员额度调整）
	Bus           *realtime.Bus
	Hooks         config.HooksConfig // 部署默认值与挂起上限
	Notifications NotificationEnqueuer
	Feed          FeedAppender
	Turns         TurnCounter // 统计的轮次近似计数（Stop 入口事件数）
	Log           *slog.Logger
}

// Service 是请求协调服务。
type Service struct {
	clock         clock.Clock
	store         RequestStore
	settings      SettingsReader
	users         QuotaReader
	bus           *realtime.Bus
	hooks         config.HooksConfig
	notifications NotificationEnqueuer
	feed          FeedAppender
	turns         TurnCounter
	log           *slog.Logger
	holds         *holdCeilings
	// 票 24：代理挑战（方向 2，给网页验签）与批准证明（方向 1，透传给
	// permission.decision）的内存暂存；零迁移，完稿即焚（challenge.go）。
	challenges *challengeBox[AgentChallenge]
	approvals  *challengeBox[model.ApprovalProof]
	// rememberTools 是“本对话内不再询问”的决策标记暂存（票 28）：与批准
	// 证明同一内存中转方式——HTTP 决策体 → 内存 → permission.decision 帧，
	// 零迁移、完稿即焚。
	rememberTools *challengeBox[bool]
}

// New 按配置构造服务。
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{
		clock:         cfg.Clock,
		store:         cfg.Store,
		settings:      cfg.Settings,
		users:         cfg.Users,
		bus:           cfg.Bus,
		hooks:         cfg.Hooks,
		notifications: cfg.Notifications,
		feed:          cfg.Feed,
		turns:         cfg.Turns,
		log:           cfg.Log,
		holds: newHoldCeilings(
			cfg.Hooks.MaxHoldsPerToken, cfg.Hooks.MaxHoldsPerUser, cfg.Hooks.MaxHoldsGlobal),
		challenges:    newChallengeBox[AgentChallenge](),
		approvals:     newChallengeBox[model.ApprovalProof](),
		rememberTools: newChallengeBox[bool](),
	}
}

// holdCeilings 是挂起上限的三层进程内计数（system-design 第 4 节）：
// 按 Token、按用户、全局。任何一层超限都走“不带回决定”。
type holdCeilings struct {
	mu     sync.Mutex
	token  map[string]int
	user   map[string]int
	global int
	limits holdLimits
}

// noUserLimit 是 acquire 的哨兵：该用户没有额度覆盖，用部署默认值。
const noUserLimit = -1

// holdLimits 是三层上限。
type holdLimits struct {
	token, user, global int
}

// newHoldCeilings 按上限构造计数器；负值按 0 处理（0 = 全部超限）。
func newHoldCeilings(perToken, perUser, global int) *holdCeilings {
	return &holdCeilings{
		token:  map[string]int{},
		user:   map[string]int{},
		limits: holdLimits{token: perToken, user: perUser, global: global},
	}
}

// acquire 占一个挂起名额：三层都未超限才占。userLimit 是该用户的额度
// 覆盖：noUserLimit 表示没有覆盖，用部署默认值；0 到默认值之间是管理员
// 下调后的上限（0 = 一个都不给挂）。返回是否占到。
func (c *holdCeilings) acquire(tokenID, userID string, userLimit int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	userMax := c.limits.user
	if userLimit != noUserLimit && (userMax <= 0 || userLimit < userMax) {
		// 覆盖只在比部署默认值更严时生效；0 是合法覆盖（全部超限）。
		userMax = userLimit
	}
	if c.limits.token > 0 && c.token[tokenID] >= c.limits.token {
		return false
	}
	if userLimit != noUserLimit {
		// 有覆盖：0 到默认值都生效（0 = 全部超限，管理员把额度下调到零）。
		if c.user[userID] >= userMax {
			return false
		}
	} else if userMax > 0 && c.user[userID] >= userMax {
		// 无覆盖：保持部署默认值的语义（<=0 不设限）。
		return false
	}
	if c.limits.global > 0 && c.global >= c.limits.global {
		return false
	}
	c.token[tokenID]++
	c.user[userID]++
	c.global++
	return true
}

// release 释放一个挂起名额。
func (c *holdCeilings) release(tokenID, userID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token[tokenID] > 0 {
		c.token[tokenID]--
	}
	if c.user[userID] > 0 {
		c.user[userID]--
	}
	if c.global > 0 {
		c.global--
	}
}

// userHoldLimit 读属主的挂起上限覆盖（users.quota_max_holds）：管理员为
// 单个用户下调的额度（api.md 第 11 节 quota 接口）。读不到用户、没有
// 覆盖（NULL）或读失败都按 noUserLimit 兜底（失败即退回：一次上报不能
// 因为读不到额度而失败）。
func (s *Service) userHoldLimit(ctx context.Context, userID string) int {
	if s.users == nil {
		return noUserLimit
	}
	u, err := s.users.GetUserByID(ctx, userID)
	if err != nil || u == nil || u.QuotaMaxHolds == nil {
		return noUserLimit
	}
	return *u.QuotaMaxHolds
}
