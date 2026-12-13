package config

import (
	"bytes"
	"fmt"
	"os"
	"strings"

	"github.com/go-viper/mapstructure/v2"
	"github.com/spf13/viper"
)

// masterKeyEnvPrefix 是主密钥编号环境变量的前缀：
// HERMES_CRYPTO_MASTER_KEYS_<编号大写> 对应 crypto.master_keys.<编号>。
const masterKeyEnvPrefix = "HERMES_CRYPTO_MASTER_KEYS_"

// utf8BOM 是 Windows 编辑器保存 UTF-8 文件时写在文件头的字节顺序标记。
// 不剥掉的话，部分 YAML 解析路径认不出第一个键，所有必填项会一起报缺。
const utf8BOM = "\xEF\xBB\xBF"

// Load 从 path 读取 YAML 配置并校验。path 为空串时不读文件，
// 只用默认值与环境变量（容器里只用环境变量部署时这样调用）。
// path 非空但文件不存在或无法解析时返回错误；文件开头带 UTF-8 BOM 时先剥掉再解析。
func Load(path string) (*Config, error) {
	v := viper.New()
	v.SetEnvPrefix("HERMES")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	v.SetConfigType("yaml")
	if path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, fmt.Errorf(
					"config file not found: %s（ConfigMap 挂载是否就绪？路径是否正确？）", path)
			}
			return nil, fmt.Errorf("failed to read config %s: %w", path, err)
		}
		if err := v.ReadConfig(bytes.NewReader(bytes.TrimPrefix(raw, []byte(utf8BOM)))); err != nil {
			return nil, fmt.Errorf("failed to read config %s: %w", path, err)
		}
	}
	setDefaults(v)
	var cfg Config
	if err := v.Unmarshal(&cfg, viper.DecodeHook(mapstructure.ComposeDecodeHookFunc(
		mapstructure.StringToTimeDurationHookFunc(), // "2h" → time.Duration
		mapstructure.StringToSliceHookFunc(","),     // 环境变量里的 "a,b" → []string
	))); err != nil {
		return nil, fmt.Errorf("failed to decode config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	return &cfg, nil
}

// setDefaults 对每个键调用 SetDefault：viper 的 Unmarshal 只认它“知道”的键，
// 缺了默认值的环境变量覆盖会静默失效。必填项默认空串或零值，交给 Validate 报错。
// 键与默认值见 system-design.md 第 5、6 节。
func setDefaults(v *viper.Viper) {
	// server
	v.SetDefault("server.host", "0.0.0.0")
	v.SetDefault("server.port", 8080)
	v.SetDefault("server.public_url", "")
	v.SetDefault("server.trusted_proxies", []string{})
	// database
	v.SetDefault("database.driver", DriverSQLite)
	v.SetDefault("database.dsn", "data/hermes.db")
	// auth
	v.SetDefault("auth.jwt_secret", "")
	v.SetDefault("auth.access_ttl", "2h")
	v.SetDefault("auth.refresh_ttl", "720h")
	// auth.step_up：高危操作邮箱二次验证（票 26）。
	v.SetDefault("auth.step_up.enabled", true)
	v.SetDefault("auth.step_up.unlock_ttl", "30m")
	v.SetDefault("auth.step_up.code_ttl", "10m")
	v.SetDefault("auth.step_up.resend_cooldown", "60s")
	v.SetDefault("auth.step_up.max_attempts", 5)
	v.SetDefault("auth.step_up.lock_duration", "30m")
	// auth.region_guard：异地登录地区守卫（票 25）。geoip_db 为空时装配层
	// 安全降级为关闭（没有数据库文件不拦截登录）。
	v.SetDefault("auth.region_guard.enabled", true)
	v.SetDefault("auth.region_guard.geoip_db", "")
	v.SetDefault("auth.region_guard.geoip_db_v6", "")
	v.SetDefault("auth.region_guard.granularity", "city")
	v.SetDefault("auth.region_guard.code_ttl", "10m")
	v.SetDefault("auth.region_guard.resend_cooldown", "60s")
	v.SetDefault("auth.region_guard.max_attempts", 5)
	v.SetDefault("auth.region_guard.lock_duration", "30m")
	// mail：必填项默认空值，Validate 报错
	v.SetDefault("mail.smtp.host", "")
	v.SetDefault("mail.smtp.port", 0)
	v.SetDefault("mail.smtp.username", "")
	v.SetDefault("mail.smtp.password", "")
	v.SetDefault("mail.smtp.from", "")
	v.SetDefault("mail.smtp.encryption", "")
	// crypto
	v.SetDefault("crypto.master_keys", map[string]string{})
	v.SetDefault("crypto.active_key", "")
	// registration
	v.SetDefault("registration.mode", RegistrationOpen)
	// setup：可选，空串表示每次启动随机生成初始化码
	v.SetDefault("setup.code", "")
	// hooks：默认值见 system-design.md 第 6 节
	v.SetDefault("hooks.grace_seconds", 15)
	v.SetDefault("hooks.wait_seconds", 300)
	v.SetDefault("hooks.presence_seconds", 300)
	v.SetDefault("hooks.followup_seconds", 60)
	v.SetDefault("hooks.instruction_ttl_hours", 72)
	v.SetDefault("hooks.max_holds_per_token", 10)
	v.SetDefault("hooks.max_holds_per_user", 30)
	v.SetDefault("hooks.max_holds_global", 2000)
	v.SetDefault("hooks.max_body_bytes", 262144)
	// agent：代理通道的默认值（ADR-0013：首帧认证 30 秒、同 IP 未认证上限 5；
	// 票 23 C0：每用户限流默认每分钟 60 次、桶容量 20）。
	v.SetDefault("agent.auth_timeout", "30s")
	v.SetDefault("agent.max_unauth_per_ip", 5)
	v.SetDefault("agent.resumable_timeout", "10s")
	v.SetDefault("agent.rate_limit_per_minute", 60)
	v.SetDefault("agent.rate_limit_burst", 20)
	// retention：默认值见 system-design.md 1.4（内容 7 天、事件流 7 天、
	// 会话 30 天、审计 180 天），与 DefaultRetention* 常量一致。
	v.SetDefault("retention.content", DefaultRetentionContent.String())
	v.SetDefault("retention.events", DefaultRetentionEvents.String())
	v.SetDefault("retention.sessions", DefaultRetentionSessions.String())
	v.SetDefault("retention.audit", DefaultRetentionAudit.String())
	// webpush：可选，不配则推送接口返回 404
	v.SetDefault("webpush.vapid_public_key", "")
	v.SetDefault("webpush.vapid_private_key", "")
	v.SetDefault("webpush.vapid_subject", "")
	// log
	v.SetDefault("log.level", "info")
	v.SetDefault("log.format", "json")

	registerMasterKeyEnv(v)
}

// registerMasterKeyEnv 扫描环境变量，把 HERMES_CRYPTO_MASTER_KEYS_<编号> 形式的
// 变量注册成 viper 已知的键。编号是部署者自己起的名字，不可能预先 SetDefault；
// 不注册的话纯环境变量部署（无配置文件）配不出密钥表。
func registerMasterKeyEnv(v *viper.Viper) {
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		id, ok := strings.CutPrefix(name, masterKeyEnvPrefix)
		if !ok || id == "" {
			continue
		}
		v.SetDefault("crypto.master_keys."+strings.ToLower(id), "")
	}
}
