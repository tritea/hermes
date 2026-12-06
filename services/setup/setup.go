// Package setup 负责首次初始化（api.md 第 13 节）：管理员不存在时提供
// 一次性初始化码与状态查询，凭码创建首个已验证管理员、设置注册方式、
// 持久化 SMTP 运行时覆盖。初始化完成后接口永久关闭；命令行
// hermes admin user add 保留（走同一份 account.CreateVerifiedUser）。
package setup

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/pkg/ratelimit"
)

// 初始化码与限流规则（票 01）：8 位无歧义字符；每个客户端地址每分钟
// 最多 10 次尝试。
const (
	// CodeLength 是初始化码的字符数。
	CodeLength = 8
	// AttemptsPerIPPerMinute 是每个客户端地址每分钟的初始化尝试上限。
	AttemptsPerIPPerMinute = 10
)

// UserStore 是初始化判定需要的用户仓储能力，由 repository/user.Store 实现。
type UserStore interface {
	CountAdmins(ctx context.Context) (int64, error)
}

// SettingsStore 是 system_settings 的读写能力，由 repository/admin.Store 实现。
type SettingsStore interface {
	GetSystemSetting(ctx context.Context, key string) (*model.SystemSetting, error)
	UpsertSystemSetting(ctx context.Context, setting *model.SystemSetting) error
}

// AccountCreator 创建直接可用的用户，由 services/account.Service 实现。
type AccountCreator interface {
	CreateVerifiedUser(ctx context.Context, email, password, role string) (*model.User, error)
}

// LoginIssuer 在初始化成功后直接签发登录，由 services/auth.Service 实现。
type LoginIssuer interface {
	IssueLogin(ctx context.Context, u *model.User) (model.IssuedLogin, error)
}

// Config 是构造参数，全部必填（Log 允许为 nil，用 slog.Default()）。
type Config struct {
	Clock                   clock.Clock
	Users                   UserStore
	Settings                SettingsStore
	Account                 AccountCreator
	Issuer                  LoginIssuer
	Codec                   mail.SecretCodec // SMTP 口令加密
	BaseSMTP                mail.SMTPConfig  // 状态查询时的回退值（配置的 mail.smtp）
	RegistrationModeDefault string           // 初始化表单的注册方式默认值（配置的 registration.mode）
	CodeFromConfig          string           // setup.code；空串表示启动时随机生成
	Log                     *slog.Logger
}

// Service 是初始化域服务。
type Service struct {
	clock                   clock.Clock
	users                   UserStore
	settings                SettingsStore
	account                 AccountCreator
	issuer                  LoginIssuer
	codec                   mail.SecretCodec
	baseSMTP                mail.SMTPConfig
	registrationModeDefault string
	log                     *slog.Logger
	attempts                *ratelimit.Limiter

	mu   sync.Mutex
	code string
}

// New 构造服务并准备初始化码：配置里给了 setup.code 就用它，否则用
// crypto/rand 生成 8 位无歧义码。每个进程（每次启动）一份；未初始化时
// 由装配层经 Code 打印，初始化成功后作废。
func New(cfg Config) (*Service, error) {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	code := strings.TrimSpace(cfg.CodeFromConfig)
	if code == "" {
		generated, err := crypto.NewReadableCode(CodeLength)
		if err != nil {
			return nil, err
		}
		code = generated
	}
	return &Service{
		clock:                   cfg.Clock,
		users:                   cfg.Users,
		settings:                cfg.Settings,
		account:                 cfg.Account,
		issuer:                  cfg.Issuer,
		codec:                   cfg.Codec,
		baseSMTP:                cfg.BaseSMTP,
		registrationModeDefault: cfg.RegistrationModeDefault,
		log:                     cfg.Log,
		attempts:                ratelimit.NewLimiter(cfg.Clock, AttemptsPerIPPerMinute, time.Minute),
		code:                    strings.ToUpper(code),
	}, nil
}

// Status 是 GET /setup/status 的回应（api.md 第 13 节）。已初始化时
// 只带 initialized=true；未初始化时带注册方式默认值与生效的 SMTP 信息，
// 绝不回传口令。
type Status struct {
	Initialized             bool        `json:"initialized"`
	RegistrationModeDefault string      `json:"registration_mode_default,omitempty"`
	SMTP                    *SMTPStatus `json:"smtp,omitempty"`
}

// SMTPStatus 是 SMTP 的展示形态：只有可回传的字段，没有口令。
type SMTPStatus struct {
	Configured bool   `json:"configured"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	From       string `json:"from"`
	Encryption string `json:"encryption"`
}

// Initialized 报告是否已初始化：库里存在至少一个 role=admin 的用户。
func (s *Service) Initialized(ctx context.Context) (bool, error) {
	count, err := s.users.CountAdmins(ctx)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// Status 返回初始化状态（api.md 第 13 节 GET /setup/status）。
func (s *Service) Status(ctx context.Context) (*Status, error) {
	initialized, err := s.Initialized(ctx)
	if err != nil {
		return nil, err
	}
	if initialized {
		return &Status{Initialized: true}, nil
	}
	override, hasOverride, err := s.smtpOverride(ctx)
	if err != nil {
		return nil, err
	}
	effective := s.baseSMTP
	if hasOverride {
		effective = mail.MergeSMTP(effective, override)
	}
	return &Status{
		Initialized:             false,
		RegistrationModeDefault: s.registrationModeDefault,
		SMTP: &SMTPStatus{
			Configured: mail.SMTPConfigured(effective),
			Host:       effective.Host,
			Port:       effective.Port,
			Username:   effective.Username,
			From:       effective.From,
			Encryption: effective.Encryption,
		},
	}, nil
}

// Code 返回当前初始化码，供装配层在启动时打印。已初始化或码已作废时
// 返回空串；读库失败返回错误（调用方只记日志，不挡启动）。
func (s *Service) Code(ctx context.Context) (string, error) {
	s.mu.Lock()
	code := s.code
	s.mu.Unlock()
	if code == "" {
		return "", nil
	}
	initialized, err := s.Initialized(ctx)
	if err != nil {
		return "", err
	}
	if initialized {
		s.invalidateIf(code)
		return "", nil
	}
	return code, nil
}

// smtpOverride 读数据库里的 SMTP 覆盖；没有设置行时报告 false。
func (s *Service) smtpOverride(ctx context.Context) (mail.SMTPConfig, bool, error) {
	row, err := s.settings.GetSystemSetting(ctx, model.SystemSettingKeySMTP)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return mail.SMTPConfig{}, false, nil
		}
		return mail.SMTPConfig{}, false, err
	}
	if row == nil {
		return mail.SMTPConfig{}, false, nil
	}
	return mail.SMTPOverrideFromSetting(row.Value, s.codec)
}

// codeMatches 做常数时间比较；大小写与首尾空白已归一化。
func (s *Service) codeMatches(got string) bool {
	s.mu.Lock()
	expected := s.code
	s.mu.Unlock()
	if expected == "" {
		return false
	}
	got = strings.ToUpper(strings.TrimSpace(got))
	return subtle.ConstantTimeCompare([]byte(expected), []byte(got)) == 1
}

// invalidate 作废初始化码（初始化成功后调用）。
func (s *Service) invalidate() {
	s.mu.Lock()
	s.code = ""
	s.mu.Unlock()
}

// invalidateIf 只在当前码仍是 code 时作废，避免并发下清掉新码。
func (s *Service) invalidateIf(code string) {
	s.mu.Lock()
	if s.code == code {
		s.code = ""
	}
	s.mu.Unlock()
}
