package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"time"
)

// 允许的取值，与 system-design.md 第 5 节一致。
const (
	DriverSQLite   = "sqlite"
	DriverPostgres = "postgres"

	RegistrationOpen   = "open"
	RegistrationClosed = "closed"

	EncryptionSTARTTLS = "starttls"
	EncryptionSMTPS    = "smtps"
	EncryptionNone     = "none"
)

// 保留期的部署默认值（system-design.md 1.4）：内容与事件流 7 天、
// 会话 30 天、审计 180 天。setDefaults 与装配层的零值兜底共用，
// 改默认值只改这里。
const (
	DefaultRetentionContent  = 168 * time.Hour
	DefaultRetentionEvents   = 168 * time.Hour
	DefaultRetentionSessions = 720 * time.Hour
	DefaultRetentionAudit    = 4320 * time.Hour
)

// 长度与范围要求，与 system-design.md 第 5、6 节一致。
const (
	// MinJWTSecretBytes 是 JWT 签名密钥的最短字节数。
	MinJWTSecretBytes = 32
	// MasterKeyBytes 是主密钥解码后的固定字节数（AES-256）。
	MasterKeyBytes = 32
)

// hooks 各窗口的取值范围（system-design.md 第 6 节）。
const (
	graceSecondsMin, graceSecondsMax          = 0, 120
	waitSecondsMin, waitSecondsMax            = 10, 540
	presenceSecondsMin, presenceSecondsMax    = 0, 3600
	followupSecondsMin, followupSecondsMax    = 0, 300
	instructionTTLHoursMin, instructionTTLMax = 1, 720
	smtpPortMin, smtpPortMax                  = 1, 65535
)

// Validate 在启动时校验必填项与取值范围：签名密钥与主密钥存在且长度足够、
// public_url 是带 HTTPS 的绝对地址、SMTP 必须配置（注册必须通过邮件验证码，
// v1 没有开关）、registration.mode 与 hooks 范围合法。
// 所有违规一起报出，每条都指明配置键，缺了直接退出。
func (c *Config) Validate() error {
	var errs []error
	errs = append(errs, c.validateServer()...)
	errs = append(errs, c.validateAuth()...)
	errs = append(errs, c.validateCrypto()...)
	errs = append(errs, c.validateMail()...)
	errs = append(errs, c.validateRegistration()...)
	errs = append(errs, c.validateHooks()...)
	errs = append(errs, c.validateRetention()...)
	errs = append(errs, c.validateDatabase()...)
	return errors.Join(errs...)
}

// validateRetention 校验保留期全部为正（到期清理按它们算截止时间，
// 零值或负值会把“还没到期”的数据清掉）。直接构造的 Config（测试）可以
// 带零值——装配层对零值按部署默认值兜底，不走这条校验。
func (c *Config) validateRetention() []error {
	var errs []error
	for _, r := range []struct {
		key   string
		value time.Duration
	}{
		{"retention.content", c.Retention.Content},
		{"retention.events", c.Retention.Events},
		{"retention.sessions", c.Retention.Sessions},
		{"retention.audit", c.Retention.Audit},
	} {
		if r.value <= 0 {
			errs = append(errs, fmt.Errorf(
				"%s 取值 %s 不合法：必须是正的时长，例如 \"168h\"", r.key, r.value))
		}
	}
	return errs
}

// validateServer 校验 public_url：能解析、是绝对地址、协议是 HTTPS。
func (c *Config) validateServer() []error {
	var errs []error
	if c.Server.PublicURL == "" {
		errs = append(errs, errors.New("server.public_url 必填：对外访问地址，邮件与推送里的链接以此为前缀"))
		return errs
	}
	u, err := url.Parse(c.Server.PublicURL)
	if err != nil {
		errs = append(errs, fmt.Errorf("server.public_url 取值 %q 无法解析: %w", c.Server.PublicURL, err))
		return errs
	}
	if u.Scheme != "https" || u.Host == "" {
		errs = append(errs, fmt.Errorf(
			"server.public_url 取值 %q 不是带 HTTPS 的绝对地址，形如 https://hermes.example.com",
			c.Server.PublicURL))
	}
	return errs
}

// validateAuth 校验签名密钥存在且足够长。错误信息只报长度，不回显密钥值。
func (c *Config) validateAuth() []error {
	var errs []error
	if c.Auth.JWTSecret == "" {
		errs = append(errs, fmt.Errorf(
			"auth.jwt_secret 必填：Access Token 的签名密钥，生成方式 openssl rand -base64 48"))
		return errs
	}
	if len(c.Auth.JWTSecret) < MinJWTSecretBytes {
		errs = append(errs, fmt.Errorf(
			"auth.jwt_secret 只有 %d 字节，至少 %d 字节；请用 openssl rand -base64 48 重新生成",
			len(c.Auth.JWTSecret), MinJWTSecretBytes))
	}
	// 地区粒度的封闭词汇（票 25）：空值表示使用默认 city（直接构造的
	// 测试配置可能不填），其余只接受 city / province。
	switch c.Auth.RegionGuard.Granularity {
	case "", "city", "province":
	default:
		errs = append(errs, fmt.Errorf(
			"auth.region_guard.granularity 取值 %q 不合法：只支持 city 或 province",
			c.Auth.RegionGuard.Granularity))
	}
	return errs
}

// validateCrypto 校验主密钥表：每个值 base64 解码后恰好 32 字节，
// active_key 指向表里的一个编号。错误信息只含编号与长度，不回显密钥值。
func (c *Config) validateCrypto() []error {
	var errs []error
	if len(c.Crypto.MasterKeys) == 0 {
		errs = append(errs, fmt.Errorf(
			"crypto.master_keys 必填：记录级加密的主密钥表，每个值是 32 字节的 base64，生成方式 openssl rand -base64 32"))
	}
	for _, id := range slices.Sorted(maps.Keys(c.Crypto.MasterKeys)) {
		raw, err := base64.StdEncoding.DecodeString(c.Crypto.MasterKeys[id])
		if err != nil {
			errs = append(errs, fmt.Errorf("crypto.master_keys.%s 不是合法的 base64: %w", id, err))
			continue
		}
		if len(raw) != MasterKeyBytes {
			errs = append(errs, fmt.Errorf(
				"crypto.master_keys.%s 解码后是 %d 字节，必须恰好 %d 字节；请用 openssl rand -base64 32 生成",
				id, len(raw), MasterKeyBytes))
		}
	}
	if c.Crypto.ActiveKey == "" {
		errs = append(errs, fmt.Errorf("crypto.active_key 必填：当前用于加密的密钥编号"))
	} else if _, ok := c.Crypto.MasterKeys[c.Crypto.ActiveKey]; !ok {
		errs = append(errs, fmt.Errorf(
			"crypto.active_key 所指的编号 %q 不在 crypto.master_keys 里", c.Crypto.ActiveKey))
	}
	return errs
}

// validateMail 校验 SMTP：全部未配时给出一条总的“必须配置”错误；
// 配了一部分时按键逐项报缺哪一项。注册必须通过邮件验证码，没有开关。
func (c *Config) validateMail() []error {
	var errs []error
	s := c.Mail.SMTP
	if s.Host == "" && s.From == "" && s.Username == "" && s.Password == "" && s.Encryption == "" && s.Port == 0 {
		errs = append(errs, fmt.Errorf(
			"mail.smtp 必填：v1 的注册必须通过邮件验证码，没有关闭邮箱验证的开关；至少配置 mail.smtp.host 与 mail.smtp.from"))
		return errs
	}
	if s.Host == "" {
		errs = append(errs, fmt.Errorf("mail.smtp.host 必填：SMTP 服务器地址"))
	}
	if s.From == "" {
		errs = append(errs, fmt.Errorf("mail.smtp.from 必填：发件人，形如 Hermes <no-reply@example.com>"))
	}
	if s.Port < smtpPortMin || s.Port > smtpPortMax {
		errs = append(errs, fmt.Errorf("mail.smtp.port 取值 %d 不合法，必须在 %d 到 %d 之间", s.Port, smtpPortMin, smtpPortMax))
	}
	switch s.Encryption {
	case EncryptionSTARTTLS, EncryptionSMTPS, EncryptionNone:
	default:
		errs = append(errs, fmt.Errorf(
			"mail.smtp.encryption 取值 %q 不合法，必须是 starttls、smtps 或 none", s.Encryption))
	}
	return errs
}

// validateRegistration 校验注册方式初始值。
func (c *Config) validateRegistration() []error {
	switch c.Registration.Mode {
	case RegistrationOpen, RegistrationClosed:
		return nil
	case "":
		return []error{fmt.Errorf("registration.mode 必填：open 或 closed")}
	default:
		return []error{fmt.Errorf(
			"registration.mode 取值 %q 不合法，必须是 open 或 closed", c.Registration.Mode)}
	}
}

// validateHooks 校验各窗口在 system-design.md 第 6 节的范围内。
func (c *Config) validateHooks() []error {
	var errs []error
	for _, r := range []struct {
		key             string
		value, min, max int
	}{
		{"hooks.grace_seconds", c.Hooks.GraceSeconds, graceSecondsMin, graceSecondsMax},
		{"hooks.wait_seconds", c.Hooks.WaitSeconds, waitSecondsMin, waitSecondsMax},
		{"hooks.presence_seconds", c.Hooks.PresenceSeconds, presenceSecondsMin, presenceSecondsMax},
		{"hooks.followup_seconds", c.Hooks.FollowupSeconds, followupSecondsMin, followupSecondsMax},
		{"hooks.instruction_ttl_hours", c.Hooks.InstructionTTLHours, instructionTTLHoursMin, instructionTTLMax},
	} {
		if r.value < r.min || r.value > r.max {
			errs = append(errs, fmt.Errorf(
				"%s 取值 %d 超出范围，必须在 %d 到 %d 之间", r.key, r.value, r.min, r.max))
		}
	}
	return errs
}

// validateDatabase 校验驱动与连接串。
func (c *Config) validateDatabase() []error {
	var errs []error
	switch c.Database.Driver {
	case DriverSQLite, DriverPostgres:
	case "":
		errs = append(errs, errors.New("database.driver 不能为空，取值必须是 sqlite 或 postgres"))
	default:
		errs = append(errs, fmt.Errorf("database.driver 取值 %q 不合法，必须是 sqlite 或 postgres", c.Database.Driver))
	}
	if c.Database.DSN == "" {
		errs = append(errs, errors.New("database.dsn 不能为空：SQLite 填文件路径，PostgreSQL 填连接串"))
	}
	return errs
}
