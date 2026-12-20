// Package config 提供 viper 配置加载与启动校验。
// 配置文件是 YAML，任何键都可以用 HERMES_ 前缀的环境变量覆盖，
// 层级用下划线连接（auth.jwt_secret → HERMES_AUTH_JWT_SECRET）。
package config

import "time"

// Config 是 Hermes 的全部配置项。
// 本工单只定义结构与加载必需的键；完整键集与校验规则在工单 02 补齐。
type Config struct {
	Server       ServerConfig       `mapstructure:"server"`
	Database     DatabaseConfig     `mapstructure:"database"`
	Auth         AuthConfig         `mapstructure:"auth"`
	Mail         MailConfig         `mapstructure:"mail"`
	Crypto       CryptoConfig       `mapstructure:"crypto"`
	Registration RegistrationConfig `mapstructure:"registration"`
	Setup        SetupConfig        `mapstructure:"setup"`
	Hooks        HooksConfig        `mapstructure:"hooks"`
	Agent        AgentConfig        `mapstructure:"agent"`
	Retention    RetentionConfig    `mapstructure:"retention"`
	WebPush      WebPushConfig      `mapstructure:"webpush"`
	Log          LogConfig          `mapstructure:"log"`
}

// ServerConfig 是 HTTP 监听与对外地址。
type ServerConfig struct {
	Host           string   `mapstructure:"host"`
	Port           int      `mapstructure:"port"`
	PublicURL      string   `mapstructure:"public_url"`
	TrustedProxies []string `mapstructure:"trusted_proxies"`
	// DocsEnabled 开关 Swagger 文档 UI（/swagger/index.html）。
	// 默认关闭：公开部署不暴露文档界面，本地开发按需打开。
	DocsEnabled bool `mapstructure:"docs_enabled"`
}

// DatabaseConfig 是数据库驱动与连接信息。
type DatabaseConfig struct {
	Driver string `mapstructure:"driver"` // sqlite 或 postgres
	DSN    string `mapstructure:"dsn"`
}

// AuthConfig 是 Access Token 的签名密钥与有效期，以及高危操作二次验证
// （票 26）的参数。
type AuthConfig struct {
	JWTSecret   string            `mapstructure:"jwt_secret"` // #nosec G117 -- 配置项本身就是机密
	AccessTTL   time.Duration     `mapstructure:"access_ttl"`
	RefreshTTL  time.Duration     `mapstructure:"refresh_ttl"`
	StepUp      StepUpConfig      `mapstructure:"step_up"`
	RegionGuard RegionGuardConfig `mapstructure:"region_guard"`
}

// RegionGuardConfig 是异地登录地区守卫（票 25，security-design §5 C1）的
// 参数。数据库文件不入库：部署者下载 ip2region xdb 后配置路径。未配置
// 路径、加载失败或没有发信渠道时装配层安全降级为关闭并打 WARN，绝不把
// 用户锁在门外。
type RegionGuardConfig struct {
	Enabled     bool   `mapstructure:"enabled"`
	GeoIPDB     string `mapstructure:"geoip_db"`    // IPv4 xdb 路径
	GeoIPDBV6   string `mapstructure:"geoip_db_v6"` // IPv6 xdb 路径，可选
	Granularity string `mapstructure:"granularity"` // city（默认）| province
	// 验证码参数与票 26 的 step_up 同一套语义：有效期、重发冷却、连续
	// 失败上限与达到上限后的锁定时长。
	CodeTTL        time.Duration `mapstructure:"code_ttl"`
	ResendCooldown time.Duration `mapstructure:"resend_cooldown"`
	MaxAttempts    int           `mapstructure:"max_attempts"`
	LockDuration   time.Duration `mapstructure:"lock_duration"`
}

// StepUpConfig 是云厂商级高危操作邮箱二次验证的参数（票 26）。
// Enabled 默认为 true；未配置 SMTP 时装配层会安全降级为关闭并打 WARN，
// 避免把管理员锁在门外。
type StepUpConfig struct {
	Enabled        bool          `mapstructure:"enabled"`
	UnlockTTL      time.Duration `mapstructure:"unlock_ttl"`      // 解锁有效期，滑动续期
	CodeTTL        time.Duration `mapstructure:"code_ttl"`        // 验证码有效期
	ResendCooldown time.Duration `mapstructure:"resend_cooldown"` // 两次发码最小间隔
	MaxAttempts    int           `mapstructure:"max_attempts"`    // 连续失败上限
	LockDuration   time.Duration `mapstructure:"lock_duration"`   // 达到上限后的锁定时长
}

// MailConfig 是 SMTP 发信配置。
type MailConfig struct {
	SMTP SMTPConfig `mapstructure:"smtp"`
}

// SMTPConfig 是单个 SMTP 账号。
type SMTPConfig struct {
	Host       string `mapstructure:"host"`
	Port       int    `mapstructure:"port"`
	Username   string `mapstructure:"username"`
	Password   string `mapstructure:"password"` // #nosec G117 -- 配置项本身就是机密
	From       string `mapstructure:"from"`
	Encryption string `mapstructure:"encryption"` // starttls | smtps | none
}

// CryptoConfig 是记录级加密的主密钥表。
type CryptoConfig struct {
	MasterKeys map[string]string `mapstructure:"master_keys"`
	ActiveKey  string            `mapstructure:"active_key"`
}

// RetentionConfig 是到期清理的保留期（system-design 1.4），
// 各项均可配；零值或负值按部署默认值兜底（app 装配归一化）。
type RetentionConfig struct {
	// Content 是 requests、notices 加密内容的保留期：到期置空，元数据保留。
	Content time.Duration `mapstructure:"content"`
	// Events 是 hook_events、user_events 的保留期：到期整行删除。
	Events time.Duration `mapstructure:"events"`
	// Sessions 是已结束（ended）或不活跃（idle）会话的保留期。
	Sessions time.Duration `mapstructure:"sessions"`
	// Audit 是 audit_log 的保留期：到期整行删除。
	Audit time.Duration `mapstructure:"audit"`
}

// RegistrationConfig 是注册方式的初始值。
type RegistrationConfig struct {
	Mode string `mapstructure:"mode"` // open | closed
}

// SetupConfig 是首次初始化的配置（api.md 第 13 节）。
type SetupConfig struct {
	// Code 固定初始化码（环境变量 HERMES_SETUP_CODE）。空串表示每次启动
	// 随机生成；未初始化时才会被使用与打印。
	Code string `mapstructure:"code"`
}

// HooksConfig 是 hook 处理的默认值与上限。
type HooksConfig struct {
	GraceSeconds        int   `mapstructure:"grace_seconds"`
	WaitSeconds         int   `mapstructure:"wait_seconds"`
	PresenceSeconds     int   `mapstructure:"presence_seconds"`
	FollowupSeconds     int   `mapstructure:"followup_seconds"`
	InstructionTTLHours int   `mapstructure:"instruction_ttl_hours"`
	MaxHoldsPerToken    int   `mapstructure:"max_holds_per_token"`
	MaxHoldsPerUser     int   `mapstructure:"max_holds_per_user"`
	MaxHoldsGlobal      int   `mapstructure:"max_holds_global"`
	MaxBodyBytes        int64 `mapstructure:"max_body_bytes"`
}

// AgentConfig 是代理通道的默认值与上限（票 01，ADR-0013）。
type AgentConfig struct {
	// AuthTimeout 是 WS 首帧认证的等待窗口（ADR-0013：30 秒）。
	AuthTimeout time.Duration `mapstructure:"auth_timeout"`
	// MaxUnauthPerIP 是同一 IP 未认证连接的并发上限（ADR-0013：5）。
	MaxUnauthPerIP int `mapstructure:"max_unauth_per_ip"`
	// ResumableTimeout 是 HTTP 等待代理回报可续开列表的上限（票 05b：10 秒）。
	ResumableTimeout time.Duration `mapstructure:"resumable_timeout"`
	// RateLimitPerMinute 是每用户对“建远程会话/续开/发消息”的限流速率
	//（票 23 C0：令牌桶，每分钟补充；0 = 关闭，测试用）。默认 60。
	RateLimitPerMinute int `mapstructure:"rate_limit_per_minute"`
	// RateLimitBurst 是限流桶容量（票 23）：允许的短时突发；缺省取
	// RateLimitPerMinute。停止全部等安全操作不限流（急停永远可达）。
	RateLimitBurst int `mapstructure:"rate_limit_burst"`
	// InterjectTimeout 是 HTTP 等待代理回 instruction.result 的上限（票 67：
	// 15 秒）。0 或负数用服务的默认值。
	InterjectTimeout time.Duration `mapstructure:"interject_timeout"`
}

// WebPushConfig 是浏览器推送的 VAPID 凭据，可选。
type WebPushConfig struct {
	VAPIDPublicKey  string `mapstructure:"vapid_public_key"`
	VAPIDPrivateKey string `mapstructure:"vapid_private_key"`
	VAPIDSubject    string `mapstructure:"vapid_subject"`
}

// LogConfig 是日志级别与格式。
type LogConfig struct {
	Level  string `mapstructure:"level"`  // debug | info | warn | error
	Format string `mapstructure:"format"` // json | text
}
