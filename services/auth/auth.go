// Package auth 负责认证域的业务：登录与登录发行（口令校验、失败退避）、
// refresh 轮换与重放检测、登录列表与吊销、改密码，以及当前用户视图。
// 新设备判定按“近 30 天无相同浏览器标识的登录”（system-design 3.7）。
package auth

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/pkg/ratelimit"
)

// 登录退避规则（system-design 第 6 节）：15 分钟内 5 次失败后开始延迟，
// 每次翻倍，最长 15 分钟，按用户与地址分别计数。
const (
	BackoffThreshold = 5
	BackoffWindow    = 15 * time.Minute
	BackoffBaseDelay = time.Minute
	BackoffMaxDelay  = 15 * time.Minute
)

// NewDeviceWindow 是新设备判定的回看窗口：近 30 天内没有相同浏览器标识的
// 登录记录就视为新设备，发提醒邮件（system-design 3.7）。
const NewDeviceWindow = 30 * 24 * time.Hour

// Transactor 把事务经 context 传播给仓储。
type Transactor interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// AuditRecorder 是审计能力，由 services/audit.Recorder 实现。
type AuditRecorder interface {
	Record(ctx context.Context, entry model.AuditEntry) error
}

// MailSender 是发信能力，由 pkg/mail.SMTPSender 实现，测试里换成记录型假渠道。
type MailSender interface {
	Send(ctx context.Context, msg mail.Message) error
}

// UserStore 是认证域用到的用户能力，由 repository/user.Store 实现。
type UserStore interface {
	GetUserByEmail(ctx context.Context, email string) (*model.User, error)
	GetUserByID(ctx context.Context, userID string) (*model.User, error)
	GetSettingsByUserID(ctx context.Context, userID string) (*model.UserSettings, error)
	UpdateUserPasswordByID(ctx context.Context, userID, passwordHash string, now time.Time) error

	// 高危操作邮箱二次验证（票 26）：验证码与账号级锁定状态。
	CreateEmailCode(ctx context.Context, code *model.EmailCode) error
	LatestEmailCodeByUser(ctx context.Context, userID, purpose string) (*model.EmailCode, error)
	LatestStepUpCodeOfSession(ctx context.Context, userID, loginSessionID, purpose string) (*model.EmailCode, error)
	ConsumeEmailCodeByID(ctx context.Context, userID, codeID, purpose string, now time.Time) (bool, error)
	BumpEmailCodeAttempts(ctx context.Context, userID, codeID, purpose string) (int, error)
	ConsumeEmailCodesOfSession(ctx context.Context, userID, loginSessionID, purpose string, now time.Time) error
	IncrementUserStepUpFailCount(ctx context.Context, userID string) (int, error)
	ResetUserStepUp(ctx context.Context, userID string, now time.Time) error
	LockUserStepUp(ctx context.Context, userID string, until, now time.Time) error
	SetLoginSessionStepUpVerifiedUntil(ctx context.Context, userID, sessionID string, until time.Time) error
	ClearLoginSessionStepUpVerifiedUntil(ctx context.Context, userID, sessionID string) error
}

// LoginSessionStore 是登录记录的仓储能力，由 repository/user.Store 实现。
type LoginSessionStore interface {
	CreateLoginSession(ctx context.Context, session *model.LoginSession) error
	GetLoginSessionByRefreshHash(ctx context.Context, refreshHash string) (*model.LoginSession, error)
	GetLoginSessionByID(ctx context.Context, userID, sessionID string) (*model.LoginSession, error)
	ListLoginSessionsByUser(ctx context.Context, userID string) ([]model.LoginSession, error)
	CountLoginSessionsByUserAgentSince(ctx context.Context, userID, userAgent string, since time.Time) (int64, error)
	RevokeLoginSessionByID(ctx context.Context, userID, sessionID, reason string, now time.Time) (bool, error)
	RevokeLoginSessionsOfFamily(ctx context.Context, userID, familyID, reason string, now time.Time) (int64, error)
	RevokeLoginSessionsOf(ctx context.Context, userID, keepSessionID, reason string, now time.Time) (int64, error)
}

// StepUpConfig 是高危操作邮箱二次验证（票 26）的参数。零值 TTL 由 New
// 兜底成安全默认值；Enabled 由装配层决定（未配置 SMTP 时会被降级为 false）。
type StepUpConfig struct {
	Enabled        bool
	UnlockTTL      time.Duration
	CodeTTL        time.Duration
	ResendCooldown time.Duration
	MaxAttempts    int
	LockDuration   time.Duration
}

// Config 是构造参数，全部必填（Log 与 Mail 允许为 nil：Mail 为 nil 时不发信）。
type Config struct {
	Clock      clock.Clock
	JWTSecret  string
	AccessTTL  time.Duration
	RefreshTTL time.Duration
	Users      UserStore
	Sessions   LoginSessionStore
	Audit      AuditRecorder
	Hasher     *crypto.PasswordHasher
	Tx         Transactor
	Mail       MailSender // nil：不发提醒邮件
	StepUp     StepUpConfig
	Log        *slog.Logger
}

// Service 是认证域服务。
type Service struct {
	clock      clock.Clock
	jwtSecret  []byte
	accessTTL  time.Duration
	refreshTTL time.Duration
	users      UserStore
	sessions   LoginSessionStore
	audit      AuditRecorder
	hasher     *crypto.PasswordHasher
	tx         Transactor
	mail       MailSender
	stepUp     StepUpConfig
	stepUpIP   *ratelimit.Limiter // 发码：每地址每小时上限
	stepUpVIP  *ratelimit.Limiter // 验证：每地址每小时上限
	backoff    *ratelimit.Backoff
	log        *slog.Logger

	dummyOnce sync.Once
	dummyHash string // 未知邮箱时的等耗时校验目标，拉平回应时间
}

// New 按配置构造服务并装配退避器。
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	stepUp := normalizeStepUpConfig(cfg.StepUp)
	return &Service{
		clock:      cfg.Clock,
		jwtSecret:  []byte(cfg.JWTSecret),
		accessTTL:  cfg.AccessTTL,
		refreshTTL: cfg.RefreshTTL,
		users:      cfg.Users,
		sessions:   cfg.Sessions,
		audit:      cfg.Audit,
		hasher:     cfg.Hasher,
		tx:         cfg.Tx,
		mail:       cfg.Mail,
		stepUp:     stepUp,
		stepUpIP:   ratelimit.NewLimiter(cfg.Clock, StepUpRequestsPerIPPerHour, time.Hour),
		stepUpVIP:  ratelimit.NewLimiter(cfg.Clock, StepUpVerifiesPerIPPerHour, time.Hour),
		backoff: ratelimit.NewBackoff(cfg.Clock, BackoffThreshold, BackoffWindow,
			BackoffBaseDelay, BackoffMaxDelay),
		log: cfg.Log,
	}
}

// LoginInput 是登录请求：只携带用户填写的数据。客户地址与
// 浏览器标识是请求范围的元数据，从 context 取（pkg/contextx）。
type LoginInput struct {
	Email    string
	Password string
}
