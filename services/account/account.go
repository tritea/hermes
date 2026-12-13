// Package account 负责用户账户域的业务：注册、邮箱验证、重发验证码、
// 找回密码的请求侧，以及管理命令行的用户增补与启停。
// 仓储接口在本包定义，由 repository/user 实现；验证通过后的直接登录
// 通过 LoginIssuer 小接口交给 services/auth。
package account

import (
	"context"
	"log/slog"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/pkg/ratelimit"
)

// 业务规则取值（system-design 第 6 节“默认值与上限”与第 4 节“限流阈值”）。
const (
	// CodeTTL 是邮箱验证码的有效期。
	CodeTTL = 30 * time.Minute
	// CodeMaxAttempts 是单个验证码允许的错误尝试次数。
	CodeMaxAttempts = 5
	// ResendCooldown 是两次重发之间的最小间隔。
	ResendCooldown = 60 * time.Second
	// ResendDailyWindow 与 ResendDailyMax 是重发的每日上限。
	ResendDailyWindow = 24 * time.Hour
	ResendDailyMax    = 5
	// RegisterPerIPPerHour 是注册接口对每个客户端地址的小时上限。
	RegisterPerIPPerHour = 5
	// ForgotPerIPPerHour 与 ForgotPerEmailPerHour 是找回密码的上限。
	ForgotPerIPPerHour    = 5
	ForgotPerEmailPerHour = 3
	// ResetTokenTTL 是找回密码令牌的有效期。
	ResetTokenTTL = 30 * time.Minute
)

// Transactor 把事务经 context 传播给仓储，由 repository.TxRunner 实现。
type Transactor interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// MailSender 是发信能力，由 pkg/mail.SMTPSender 实现，测试里换成记录型假渠道。
type MailSender interface {
	Send(ctx context.Context, msg mail.Message) error
}

// AuditRecorder 是审计能力，由 services/audit.Recorder 实现。
type AuditRecorder interface {
	Record(ctx context.Context, entry model.AuditEntry) error
}

// UserStore 是账户域仓储能力，由 repository/user.Store 实现。
// 全部方法都带属主或业务键条件，没有裸主键直取（ADR-0006）。
type UserStore interface {
	CreateUser(ctx context.Context, u *model.User) error
	GetUserByEmail(ctx context.Context, email string) (*model.User, error)
	GetUserByID(ctx context.Context, userID string) (*model.User, error)
	EmailExists(ctx context.Context, email string) (bool, error)
	HasAnyUser(ctx context.Context) (bool, error)
	ListUsers(ctx context.Context) ([]model.User, error)
	SetUserStatusByID(ctx context.Context, userID, status string, now time.Time) error
	ActivateUserByID(ctx context.Context, userID string, now time.Time) error
	CountActiveAdmins(ctx context.Context) (int64, error)
	CreateEmailCode(ctx context.Context, code *model.EmailCode) error
	LatestEmailCodeByUser(ctx context.Context, userID, purpose string) (*model.EmailCode, error)
	CountEmailCodesCreatedSince(ctx context.Context, userID, purpose string, since time.Time) (int64, error)
	ConsumeEmailCodeByID(ctx context.Context, userID, codeID, purpose string, now time.Time) (bool, error)
	BumpEmailCodeAttempts(ctx context.Context, userID, codeID, purpose string) (int, error)
	ConsumeEmailCodesOf(ctx context.Context, userID, purpose string, now time.Time) error
	CreateSettings(ctx context.Context, settings *model.UserSettings) error
	CreatePasswordReset(ctx context.Context, reset *model.PasswordReset) error
	GetPasswordResetByTokenHash(ctx context.Context, tokenHash string) (*model.PasswordReset, error)
	ConsumePasswordResetByID(ctx context.Context, userID, resetID string, now time.Time) (bool, error)
	UpdateUserPasswordByID(ctx context.Context, userID, passwordHash string, now time.Time) error
	RevokeLoginSessionsOf(ctx context.Context, userID, keepSessionID, reason string, now time.Time) (int64, error)
}

// LoginIssuer 在验证通过后直接登录：由 services/auth 实现，
// 返回的登录写入与调用方的事务同流（context 传播）。
// 客户地址与浏览器标识由实现方从 context 取（pkg/contextx）。
type LoginIssuer interface {
	IssueLogin(ctx context.Context, u *model.User) (model.IssuedLogin, error)
}

// RegistrationGate 是注册开关（票 14）：注册入口读它决定放行与否。
// 由 services/admin.Service 实现（system_settings.registration_mode）。
// nil 表示没有开关——回退到票 03 的引导规则（第一个用户出现之前关闭）。
type RegistrationGate interface {
	RegistrationOpen(ctx context.Context) (bool, error)
}

// Config 是构造参数，全部必填（Log 允许为 nil，用 slog.Default()）。
type Config struct {
	Clock     clock.Clock
	PublicURL string // 对外访问地址，重置链接以此为前缀
	Mail      MailSender
	Users     UserStore
	Gate      RegistrationGate // 注册开关（票 14）；nil 走引导规则兜底
	Audit     AuditRecorder
	Hasher    *crypto.PasswordHasher
	Tx        Transactor
	Issuer    LoginIssuer
	Log       *slog.Logger
}

// Service 是账户域服务。
type Service struct {
	clock     clock.Clock
	publicURL string
	mail      MailSender
	users     UserStore
	gate      RegistrationGate
	audit     AuditRecorder
	hasher    *crypto.PasswordHasher
	tx        Transactor
	issuer    LoginIssuer
	log       *slog.Logger

	registerIP  *ratelimit.Limiter // 每地址每小时 5 次
	resendCool  *ratelimit.Limiter // 每邮箱 60 秒一次
	resendDaily *ratelimit.Limiter // 每邮箱每天 5 次
	forgotIP    *ratelimit.Limiter // 每地址每小时 5 次
	forgotEmail *ratelimit.Limiter // 每邮箱每小时 3 次
}

// New 按配置构造服务，并在内部装配限流器（阈值是本包常量）。
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{
		clock:       cfg.Clock,
		publicURL:   cfg.PublicURL,
		mail:        cfg.Mail,
		users:       cfg.Users,
		gate:        cfg.Gate,
		audit:       cfg.Audit,
		hasher:      cfg.Hasher,
		tx:          cfg.Tx,
		issuer:      cfg.Issuer,
		log:         cfg.Log,
		registerIP:  ratelimit.NewLimiter(cfg.Clock, RegisterPerIPPerHour, time.Hour),
		resendCool:  ratelimit.NewLimiter(cfg.Clock, 1, ResendCooldown),
		resendDaily: ratelimit.NewLimiter(cfg.Clock, ResendDailyMax, ResendDailyWindow),
		forgotIP:    ratelimit.NewLimiter(cfg.Clock, ForgotPerIPPerHour, time.Hour),
		forgotEmail: ratelimit.NewLimiter(cfg.Clock, ForgotPerEmailPerHour, time.Hour),
	}
}

// 请求体只装业务字段。客户地址与浏览器标识是请求元数据：一律从 context
// 取（pkg/contextx），传输层在入口写入一次，不作为参数或字段层层传递。

// RegisterInput 是注册请求。
type RegisterInput struct {
	Email    string
	Password string
}

// ResendInput 是重发验证码请求。
type ResendInput struct {
	Email string
}

// VerifyInput 是验证邮箱请求：验证通过后直接登录。
type VerifyInput struct {
	Email string
	Code  string
}

// ForgotInput 是找回密码请求。
type ForgotInput struct {
	Email string
}
