package config_test

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"git.podcode.net/podcode/hermes/pkg/config"
)

// testMasterKey 是确定的测试主密钥：32 字节、标准 base64。
// 只为测试生成，禁止用于生产。
var testMasterKey = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))

// fileSecret 写进配置文件的密钥；envSecret 通过环境变量覆盖它。
var (
	fileSecret = strings.Repeat("a", 48)
	envSecret  = strings.Repeat("b", 64)
)

// validConfig 返回一份通过全部校验的配置，用例只改动其中一个字段。
func validConfig() *config.Config {
	cfg := &config.Config{}
	cfg.Server.Host = "127.0.0.1"
	cfg.Server.Port = 8080
	cfg.Server.PublicURL = "https://hermes.test"
	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = "data/hermes.db"
	cfg.Auth.JWTSecret = fileSecret
	cfg.Auth.AccessTTL = 2 * time.Hour
	cfg.Auth.RefreshTTL = 720 * time.Hour
	cfg.Mail.SMTP = config.SMTPConfig{
		Host:       "smtp.test",
		Port:       587,
		Username:   "no-reply@hermes.test",
		Password:   "pw",
		From:       "Hermes <no-reply@hermes.test>",
		Encryption: "starttls",
	}
	cfg.Crypto.MasterKeys = map[string]string{"k1": testMasterKey}
	cfg.Crypto.ActiveKey = "k1"
	cfg.Registration.Mode = "open"
	cfg.Hooks = config.HooksConfig{
		GraceSeconds:        15,
		WaitSeconds:         300,
		PresenceSeconds:     300,
		FollowupSeconds:     60,
		InstructionTTLHours: 72,
		MaxHoldsPerToken:    10,
		MaxHoldsPerUser:     30,
		MaxHoldsGlobal:      2000,
		MaxBodyBytes:        262144,
	}
	cfg.Retention = config.RetentionConfig{
		Content:  config.DefaultRetentionContent,
		Events:   config.DefaultRetentionEvents,
		Sessions: config.DefaultRetentionSessions,
		Audit:    config.DefaultRetentionAudit,
	}
	cfg.Log.Level = "info"
	cfg.Log.Format = "json"
	return cfg
}

// validYAML 是一份完整的合法配置文件文本。
func validYAML() string {
	return `server:
  public_url: "https://hermes.test"
database:
  driver: sqlite
  dsn: "data/hermes-test.db"
auth:
  jwt_secret: "` + fileSecret + `"
  access_ttl: 2h
  refresh_ttl: 720h
mail:
  smtp:
    host: "smtp.test"
    port: 587
    username: "no-reply@hermes.test"
    password: "pw"
    from: "Hermes <no-reply@hermes.test>"
    encryption: starttls
crypto:
  active_key: "k1"
  master_keys:
    k1: "` + testMasterKey + `"
registration:
  mode: open
`
}

// setRequiredEnv 用环境变量补齐全部必填项，模拟纯环境变量部署。
func setRequiredEnv(t *testing.T) {
	t.Helper()
	t.Setenv("HERMES_SERVER_PUBLIC_URL", "https://hermes.test")
	t.Setenv("HERMES_AUTH_JWT_SECRET", envSecret)
	t.Setenv("HERMES_MAIL_SMTP_HOST", "smtp.test")
	t.Setenv("HERMES_MAIL_SMTP_PORT", "587")
	t.Setenv("HERMES_MAIL_SMTP_FROM", "Hermes <no-reply@hermes.test>")
	t.Setenv("HERMES_MAIL_SMTP_ENCRYPTION", "starttls")
	t.Setenv("HERMES_CRYPTO_ACTIVE_KEY", "k1")
	t.Setenv("HERMES_CRYPTO_MASTER_KEYS_K1", testMasterKey)
}

func writeConfigFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

func TestLoad_Defaults_WhenOnlyRequiredKeysSet(t *testing.T) {
	setRequiredEnv(t)
	cfg, err := config.Load("")
	require.NoError(t, err)

	assert.Equal(t, "0.0.0.0", cfg.Server.Host)
	assert.Equal(t, 8080, cfg.Server.Port)
	assert.Empty(t, cfg.Server.TrustedProxies)
	assert.Equal(t, "sqlite", cfg.Database.Driver)
	assert.Equal(t, "data/hermes.db", cfg.Database.DSN)
	assert.Equal(t, 2*time.Hour, cfg.Auth.AccessTTL)
	assert.Equal(t, 720*time.Hour, cfg.Auth.RefreshTTL)
	assert.Equal(t, "", cfg.Mail.SMTP.Username)
	assert.Equal(t, "open", cfg.Registration.Mode)
	assert.Equal(t, 15, cfg.Hooks.GraceSeconds)
	assert.Equal(t, 300, cfg.Hooks.WaitSeconds)
	assert.Equal(t, 300, cfg.Hooks.PresenceSeconds)
	assert.Equal(t, 60, cfg.Hooks.FollowupSeconds)
	assert.Equal(t, 72, cfg.Hooks.InstructionTTLHours)
	assert.Equal(t, 10, cfg.Hooks.MaxHoldsPerToken)
	assert.Equal(t, 30, cfg.Hooks.MaxHoldsPerUser)
	assert.Equal(t, 2000, cfg.Hooks.MaxHoldsGlobal)
	assert.Equal(t, int64(262144), cfg.Hooks.MaxBodyBytes)
	assert.Empty(t, cfg.WebPush.VAPIDPublicKey)
	// retention 的部署默认值（system-design 1.4）：内容与事件流 7 天、
	// 会话 30 天、审计 180 天。
	assert.Equal(t, config.DefaultRetentionContent, cfg.Retention.Content)
	assert.Equal(t, config.DefaultRetentionEvents, cfg.Retention.Events)
	assert.Equal(t, config.DefaultRetentionSessions, cfg.Retention.Sessions)
	assert.Equal(t, config.DefaultRetentionAudit, cfg.Retention.Audit)
	assert.Equal(t, "info", cfg.Log.Level)
	assert.Equal(t, "json", cfg.Log.Format)
}

func TestLoad_MissingRequiredKeys_FailsNamingEach(t *testing.T) {
	_, err := config.Load("")
	require.Error(t, err, "什么必填项都不给时必须报错")
	for _, key := range []string{
		"auth.jwt_secret", "server.public_url", "mail.smtp",
		"crypto.master_keys", "crypto.active_key",
	} {
		assert.Contains(t, err.Error(), key, "错误信息应指明缺失的键 %s", key)
	}
}

func TestLoad_EnvSecretOverridesFile(t *testing.T) {
	path := writeConfigFile(t, validYAML())
	cfg, err := config.Load(path)
	require.NoError(t, err)
	assert.Equal(t, fileSecret, cfg.Auth.JWTSecret, "没有环境变量时用文件里的密钥")

	t.Setenv("HERMES_AUTH_JWT_SECRET", envSecret)
	cfg, err = config.Load(path)
	require.NoError(t, err)
	assert.Equal(t, envSecret, cfg.Auth.JWTSecret, "环境变量必须优先于配置文件")
}

func TestLoad_MasterKeys_FromEnvOnly(t *testing.T) {
	setRequiredEnv(t)
	cfg, err := config.Load("")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"k1": testMasterKey}, cfg.Crypto.MasterKeys)
	assert.Equal(t, "k1", cfg.Crypto.ActiveKey)
}

func TestLoad_MasterKeys_FileAndEnvMerge(t *testing.T) {
	k2 := base64.StdEncoding.EncodeToString([]byte("abcdefghijklmnopqrstuvwxyz012345"))
	t.Setenv("HERMES_CRYPTO_MASTER_KEYS_K2", k2)
	path := writeConfigFile(t, validYAML())
	cfg, err := config.Load(path)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"k1": testMasterKey, "k2": k2}, cfg.Crypto.MasterKeys,
		"文件里的编号与环境变量新增的编号应合并")
}

func TestLoad_FromYAMLFile(t *testing.T) {
	cfg, err := config.Load(writeConfigFile(t, validYAML()))
	require.NoError(t, err)
	assert.Equal(t, "https://hermes.test", cfg.Server.PublicURL)
	assert.Equal(t, "sqlite", cfg.Database.Driver)
	assert.Equal(t, 2*time.Hour, cfg.Auth.AccessTTL, "时长字段应从 \"2h\" 解析")
	assert.Equal(t, 720*time.Hour, cfg.Auth.RefreshTTL)
	assert.Equal(t, 587, cfg.Mail.SMTP.Port)
	assert.Equal(t, "starttls", cfg.Mail.SMTP.Encryption)
	assert.Equal(t, "k1", cfg.Crypto.ActiveKey)
	assert.Equal(t, testMasterKey, cfg.Crypto.MasterKeys["k1"])
	assert.Equal(t, "open", cfg.Registration.Mode)
}

func TestLoad_MissingExplicitFile_Fails(t *testing.T) {
	_, err := config.Load(filepath.Join(t.TempDir(), "nope.yaml"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nope.yaml")
}

func TestValidate_RejectsInvalidValues(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*config.Config)
		wantKey string
		wantMsg string // 期望错误信息里出现的关键片段；空串表示只查键名
	}{
		{
			name:    "jwt_secret_missing",
			mutate:  func(c *config.Config) { c.Auth.JWTSecret = "" },
			wantKey: "auth.jwt_secret",
		},
		{
			name:    "jwt_secret_too_short",
			mutate:  func(c *config.Config) { c.Auth.JWTSecret = strings.Repeat("x", 31) },
			wantKey: "auth.jwt_secret",
			wantMsg: "32",
		},
		{
			name:    "master_keys_missing",
			mutate:  func(c *config.Config) { c.Crypto.MasterKeys = nil },
			wantKey: "crypto.master_keys",
		},
		{
			name: "master_key_bad_base64",
			mutate: func(c *config.Config) {
				c.Crypto.MasterKeys["k1"] = "not base64!!"
			},
			wantKey: "crypto.master_keys.k1",
			wantMsg: "base64",
		},
		{
			name: "master_key_wrong_size",
			mutate: func(c *config.Config) {
				c.Crypto.MasterKeys["k1"] = base64.StdEncoding.EncodeToString([]byte("too short"))
			},
			wantKey: "crypto.master_keys.k1",
			wantMsg: "32",
		},
		{
			name:    "active_key_missing",
			mutate:  func(c *config.Config) { c.Crypto.ActiveKey = "" },
			wantKey: "crypto.active_key",
		},
		{
			name:    "active_key_unknown_id",
			mutate:  func(c *config.Config) { c.Crypto.ActiveKey = "k9" },
			wantKey: "crypto.active_key",
		},
		{
			name:    "public_url_missing",
			mutate:  func(c *config.Config) { c.Server.PublicURL = "" },
			wantKey: "server.public_url",
		},
		{
			name:    "public_url_not_https",
			mutate:  func(c *config.Config) { c.Server.PublicURL = "http://hermes.test" },
			wantKey: "server.public_url",
		},
		{
			name:    "public_url_no_host",
			mutate:  func(c *config.Config) { c.Server.PublicURL = "https://" },
			wantKey: "server.public_url",
		},
		{
			name:    "public_url_relative_path",
			mutate:  func(c *config.Config) { c.Server.PublicURL = "/hermes" },
			wantKey: "server.public_url",
		},
		{
			name:    "public_url_unparsable",
			mutate:  func(c *config.Config) { c.Server.PublicURL = "https://hermes.test:port" },
			wantKey: "server.public_url",
		},
		{
			name: "smtp_all_missing",
			mutate: func(c *config.Config) {
				c.Mail.SMTP = config.SMTPConfig{}
			},
			wantKey: "mail.smtp",
			wantMsg: "邮件验证码",
		},
		{
			name:    "smtp_host_missing",
			mutate:  func(c *config.Config) { c.Mail.SMTP.Host = "" },
			wantKey: "mail.smtp.host",
		},
		{
			name:    "smtp_from_missing",
			mutate:  func(c *config.Config) { c.Mail.SMTP.From = "" },
			wantKey: "mail.smtp.from",
		},
		{
			name:    "smtp_port_out_of_range",
			mutate:  func(c *config.Config) { c.Mail.SMTP.Port = 0 },
			wantKey: "mail.smtp.port",
		},
		{
			name:    "smtp_encryption_unknown",
			mutate:  func(c *config.Config) { c.Mail.SMTP.Encryption = "tls" },
			wantKey: "mail.smtp.encryption",
		},
		{
			name:    "registration_mode_unknown",
			mutate:  func(c *config.Config) { c.Registration.Mode = "invite" },
			wantKey: "registration.mode",
		},
		{
			name:    "registration_mode_empty",
			mutate:  func(c *config.Config) { c.Registration.Mode = "" },
			wantKey: "registration.mode",
		},
		{
			name:    "hooks_grace_below_range",
			mutate:  func(c *config.Config) { c.Hooks.GraceSeconds = -1 },
			wantKey: "hooks.grace_seconds",
		},
		{
			name:    "hooks_grace_above_range",
			mutate:  func(c *config.Config) { c.Hooks.GraceSeconds = 121 },
			wantKey: "hooks.grace_seconds",
		},
		{
			name:    "hooks_wait_below_range",
			mutate:  func(c *config.Config) { c.Hooks.WaitSeconds = 9 },
			wantKey: "hooks.wait_seconds",
		},
		{
			name:    "hooks_wait_above_range",
			mutate:  func(c *config.Config) { c.Hooks.WaitSeconds = 541 },
			wantKey: "hooks.wait_seconds",
		},
		{
			name:    "hooks_presence_above_range",
			mutate:  func(c *config.Config) { c.Hooks.PresenceSeconds = 3601 },
			wantKey: "hooks.presence_seconds",
		},
		{
			name:    "hooks_followup_above_range",
			mutate:  func(c *config.Config) { c.Hooks.FollowupSeconds = 301 },
			wantKey: "hooks.followup_seconds",
		},
		{
			name:    "hooks_instruction_ttl_zero",
			mutate:  func(c *config.Config) { c.Hooks.InstructionTTLHours = 0 },
			wantKey: "hooks.instruction_ttl_hours",
		},
		{
			name:    "hooks_instruction_ttl_above_range",
			mutate:  func(c *config.Config) { c.Hooks.InstructionTTLHours = 721 },
			wantKey: "hooks.instruction_ttl_hours",
		},
		{
			name:    "region_granularity_unknown",
			mutate:  func(c *config.Config) { c.Auth.RegionGuard.Granularity = "district" },
			wantKey: "auth.region_guard.granularity",
		},
		{
			name:    "driver_unknown",
			mutate:  func(c *config.Config) { c.Database.Driver = "etcd" },
			wantKey: "database.driver",
		},
		{
			name:    "dsn_missing",
			mutate:  func(c *config.Config) { c.Database.DSN = "" },
			wantKey: "database.dsn",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			tc.mutate(cfg)
			err := cfg.Validate()
			require.Error(t, err, "改坏的配置必须被拒绝")
			assert.Contains(t, err.Error(), tc.wantKey, "错误信息应指明配置键")
			if tc.wantMsg != "" {
				assert.Contains(t, err.Error(), tc.wantMsg)
			}
		})
	}
}

func TestValidate_AcceptsValidAndBoundaryValues(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*config.Config)
	}{
		{"base_valid", func(*config.Config) {}},
		{"jwt_secret_exactly_32_bytes", func(c *config.Config) { c.Auth.JWTSecret = strings.Repeat("x", 32) }},
		{"master_key_exactly_32_bytes", func(*config.Config) {}},
		{"hooks_grace_zero", func(c *config.Config) { c.Hooks.GraceSeconds = 0 }},
		{"hooks_grace_max", func(c *config.Config) { c.Hooks.GraceSeconds = 120 }},
		{"hooks_wait_min", func(c *config.Config) { c.Hooks.WaitSeconds = 10 }},
		{"hooks_wait_max", func(c *config.Config) { c.Hooks.WaitSeconds = 540 }},
		{"hooks_presence_zero", func(c *config.Config) { c.Hooks.PresenceSeconds = 0 }},
		{"hooks_presence_max", func(c *config.Config) { c.Hooks.PresenceSeconds = 3600 }},
		{"hooks_followup_zero", func(c *config.Config) { c.Hooks.FollowupSeconds = 0 }},
		{"hooks_followup_max", func(c *config.Config) { c.Hooks.FollowupSeconds = 300 }},
		{"hooks_ttl_min", func(c *config.Config) { c.Hooks.InstructionTTLHours = 1 }},
		{"hooks_ttl_max", func(c *config.Config) { c.Hooks.InstructionTTLHours = 720 }},
		{"registration_closed", func(c *config.Config) { c.Registration.Mode = "closed" }},
		{"smtp_encryption_none", func(c *config.Config) { c.Mail.SMTP.Encryption = "none" }},
		{"smtp_encryption_smtps", func(c *config.Config) { c.Mail.SMTP.Encryption = "smtps" }},
		{"region_granularity_city", func(c *config.Config) { c.Auth.RegionGuard.Granularity = "city" }},
		{"region_granularity_province", func(c *config.Config) { c.Auth.RegionGuard.Granularity = "province" }},
		{"region_granularity_empty_defaults_to_city", func(c *config.Config) { c.Auth.RegionGuard.Granularity = "" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			tc.mutate(cfg)
			require.NoError(t, cfg.Validate())
		})
	}
	for _, driver := range []string{"sqlite", "postgres"} {
		cfg := validConfig()
		cfg.Database.Driver = driver
		require.NoError(t, cfg.Validate(), "driver %s 应当合法", driver)
	}
}

// 校验失败时绝不能把密钥值带进错误信息：错误会进日志与 stderr。
func TestValidate_ShortSecret_ErrorDoesNotContainSecret(t *testing.T) {
	secret := strings.Repeat("s3cret-", 4) // 28 字节，不足 32
	cfg := validConfig()
	cfg.Auth.JWTSecret = secret
	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "auth.jwt_secret")
	assert.NotContains(t, err.Error(), secret, "错误信息不得泄露密钥值")

	master := "tooshort" // 合法 base64，解码后不足 32 字节
	cfg.Crypto.MasterKeys = map[string]string{"k1": master}
	err = cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "crypto.master_keys.k1")
	assert.NotContains(t, err.Error(), master, "错误信息不得泄露主密钥值")
}

// TestValidate_RetentionMustBePositive 保留期全部为正：零值或负值会把
// “还没到期”的数据清掉，启动时就得报出来。
func TestValidate_RetentionMustBePositive(t *testing.T) {
	base := validConfig()
	base.Retention = config.RetentionConfig{
		Content: config.DefaultRetentionContent, Events: config.DefaultRetentionEvents,
		Sessions: config.DefaultRetentionSessions, Audit: config.DefaultRetentionAudit,
	}
	require.NoError(t, base.Validate())

	for _, tc := range []struct {
		name string
		mut  func(*config.RetentionConfig)
		key  string
	}{
		{"content_zero", func(r *config.RetentionConfig) { r.Content = 0 }, "retention.content"},
		{"events_negative", func(r *config.RetentionConfig) { r.Events = -time.Hour }, "retention.events"},
		{"sessions_zero", func(r *config.RetentionConfig) { r.Sessions = 0 }, "retention.sessions"},
		{"audit_zero", func(r *config.RetentionConfig) { r.Audit = 0 }, "retention.audit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := base
			tc.mut(&c.Retention)
			err := c.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.key)
		})
	}
}

// exampleStepUpKeys / exampleRegionGuardKeys 是两份 etc 配置样例里必须出现的
// 键（与 pkg/config 的 mapstructure 标签一一对应，票 30）。
var (
	exampleStepUpKeys = []string{
		"enabled", "unlock_ttl", "code_ttl", "resend_cooldown",
		"max_attempts", "lock_duration",
	}
	exampleRegionGuardKeys = []string{
		"enabled", "geoip_db", "geoip_db_v6", "granularity",
		"code_ttl", "resend_cooldown", "max_attempts", "lock_duration",
	}
)

// TestLoad_ExampleConfigsParse 钉住 etc/ 下的两份配置样例（票 30）：必须能被
// 真实加载器原样解析，且新增的 auth.step_up / auth.region_guard 两段与文档
// 默认值一致、键名与加载器完全对齐。样例里的 REPLACE/change-me 占位密钥用
// 环境变量覆盖，断言不依赖示例值本身。
func TestLoad_ExampleConfigsParse(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	etcDir := filepath.Join(filepath.Dir(file), "..", "..", "etc")

	for _, name := range []string{"config.example.yaml", "config.production.yaml.example"} {
		t.Run(name, func(t *testing.T) {
			setRequiredEnv(t)
			path := filepath.Join(etcDir, name)

			cfg, err := config.Load(path)
			require.NoError(t, err, "样例 %s 必须能被真实加载器解析", name)

			assert.True(t, cfg.Auth.StepUp.Enabled)
			assert.Equal(t, 30*time.Minute, cfg.Auth.StepUp.UnlockTTL)
			assert.Equal(t, 10*time.Minute, cfg.Auth.StepUp.CodeTTL)
			assert.Equal(t, 60*time.Second, cfg.Auth.StepUp.ResendCooldown)
			assert.Equal(t, 5, cfg.Auth.StepUp.MaxAttempts)
			assert.Equal(t, 30*time.Minute, cfg.Auth.StepUp.LockDuration)

			assert.True(t, cfg.Auth.RegionGuard.Enabled)
			assert.Empty(t, cfg.Auth.RegionGuard.GeoIPDB)
			assert.Empty(t, cfg.Auth.RegionGuard.GeoIPDBV6)
			assert.Equal(t, "city", cfg.Auth.RegionGuard.Granularity)
			assert.Equal(t, 10*time.Minute, cfg.Auth.RegionGuard.CodeTTL)
			assert.Equal(t, 60*time.Second, cfg.Auth.RegionGuard.ResendCooldown)
			assert.Equal(t, 5, cfg.Auth.RegionGuard.MaxAttempts)
			assert.Equal(t, 30*time.Minute, cfg.Auth.RegionGuard.LockDuration)

			// 键名逐一对上：只断言值抓不到“拼错后回落默认值”的情况，这里
			// 直接检查样例里的键集合。
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			var doc map[string]any
			require.NoError(t, yaml.Unmarshal(raw, &doc))
			auth, ok := doc["auth"].(map[string]any)
			require.True(t, ok, "样例必须有 auth 段")
			assert.ElementsMatch(t, exampleStepUpKeys, mapKeys(auth["step_up"]))
			assert.ElementsMatch(t, exampleRegionGuardKeys, mapKeys(auth["region_guard"]))
		})
	}
}

// mapKeys 取 YAML 映射的键集合；不是映射时返回 nil（用例会以不匹配失败）。
func mapKeys(value any) []string {
	m, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	return keys
}

// TestLoad_Retention_FromYAML 保留期可配：YAML 里的值覆盖部署默认值。
func TestLoad_Retention_FromYAML(t *testing.T) {
	path := writeConfigFile(t, validYAML()+`
retention:
  content: "48h"
  events: "24h"
  sessions: "2160h"
  audit: "8760h"
`)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	assert.Equal(t, 48*time.Hour, cfg.Retention.Content)
	assert.Equal(t, 24*time.Hour, cfg.Retention.Events)
	assert.Equal(t, 2160*time.Hour, cfg.Retention.Sessions)
	assert.Equal(t, 8760*time.Hour, cfg.Retention.Audit)
}

// TestLoad_AgentInterjectTimeout 票 67：agent.interject_timeout 从 YAML 解析
// 为时长；缺省为零值（服务层兜底默认 15 秒）。
func TestLoad_AgentInterjectTimeout(t *testing.T) {
	setRequiredEnv(t)
	body := `server:
  public_url: "https://hermes.test"
agent:
  interject_timeout: 8s
`
	cfg, err := config.Load(writeConfigFile(t, body))
	require.NoError(t, err)
	assert.Equal(t, 8*time.Second, cfg.Agent.InterjectTimeout)

	cfg, err = config.Load("")
	require.NoError(t, err)
	assert.Zero(t, cfg.Agent.InterjectTimeout, "缺省零值，服务层兜底 15 秒")
}
