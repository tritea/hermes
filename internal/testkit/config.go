// testkit 的固定配置：确定的密钥、URL 与 hook 默认值，
// 让所有黑盒用例在同样的参数下运行。
package testkit

import (
	"encoding/base64"
	"testing"
	"time"

	"git.podcode.net/podcode/hermes/pkg/config"
)

// NewTestConfig 返回一份确定值的配置。字段随后续工单启用而补充，
// 密钥只为测试生成，禁止用于生产。
func NewTestConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := &config.Config{}
	cfg.Server.Host = "127.0.0.1"
	cfg.Server.Port = 0
	cfg.Server.PublicURL = "https://hermes.test"
	cfg.Server.TrustedProxies = nil
	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = "testkit"
	cfg.Auth.JWTSecret = "testkit-jwt-secret-0123456789abcdef0123456789abcdef"
	cfg.Auth.AccessTTL = 2 * time.Hour
	cfg.Auth.RefreshTTL = 720 * time.Hour
	// 高危操作二次验证（票 26）：既有 HTTP 用例默认不启用守卫；专门的
	// 用例把 Enabled 改成 true 并用假邮件渠道收码。
	// 异地登录地区守卫（票 25）：既有 HTTP 用例默认不启用；专门用例把
	// Enabled 改成 true 并注入内存解析器与假邮件渠道。
	cfg.Auth.RegionGuard = config.RegionGuardConfig{
		Enabled:        false,
		Granularity:    "city",
		CodeTTL:        10 * time.Minute,
		ResendCooldown: 60 * time.Second,
		MaxAttempts:    5,
		LockDuration:   30 * time.Minute,
	}
	cfg.Auth.StepUp = config.StepUpConfig{
		Enabled:        false,
		UnlockTTL:      30 * time.Minute,
		CodeTTL:        10 * time.Minute,
		ResendCooldown: 60 * time.Second,
		MaxAttempts:    5,
		LockDuration:   30 * time.Minute,
	}
	cfg.Mail.SMTP.Host = "smtp.test"
	cfg.Mail.SMTP.Port = 587
	cfg.Mail.SMTP.Username = "no-reply@hermes.test"
	cfg.Mail.SMTP.Password = "testkit-smtp-password"
	cfg.Mail.SMTP.From = "Hermes <no-reply@hermes.test>"
	cfg.Mail.SMTP.Encryption = "starttls"
	cfg.Crypto.MasterKeys = map[string]string{
		"k1": base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")),
	}
	cfg.Crypto.ActiveKey = "k1"
	cfg.Registration.Mode = "open"
	cfg.Hooks.GraceSeconds = 15
	cfg.Hooks.WaitSeconds = 300
	cfg.Hooks.PresenceSeconds = 300
	cfg.Hooks.FollowupSeconds = 60
	cfg.Hooks.InstructionTTLHours = 72
	cfg.Hooks.MaxHoldsPerToken = 10
	cfg.Hooks.MaxHoldsPerUser = 30
	cfg.Hooks.MaxHoldsGlobal = 2000
	cfg.Hooks.MaxBodyBytes = 256 << 10
	// 代理通道（票 01，ADR-0013）：默认参数与生产一致；认证超时用例自己
	// 覆盖成更短的值。
	cfg.Agent = config.AgentConfig{
		AuthTimeout:      30 * time.Second,
		MaxUnauthPerIP:   5,
		ResumableTimeout: 10 * time.Second,
	}
	// 保留期（票 15）：显式给部署默认值，装配层对零值也会兜底。
	cfg.Retention = config.RetentionConfig{
		Content:  config.DefaultRetentionContent,
		Events:   config.DefaultRetentionEvents,
		Sessions: config.DefaultRetentionSessions,
		Audit:    config.DefaultRetentionAudit,
	}
	// 浏览器推送（票 13）：测试固定一对 VAPID 密钥（只用于测试），
	// 推送在用例里默认可用；“未配置”的用例用 WithoutWebPush 清掉。
	cfg.WebPush = config.WebPushConfig{
		VAPIDPublicKey:  testVAPIDPublicKey,
		VAPIDPrivateKey: testVAPIDPrivateKey,
		VAPIDSubject:    "mailto:test@hermes.test",
	}
	cfg.Log.Level = "warn" // 测试输出保持安静
	cfg.Log.Format = "json"
	return cfg
}

// 测试固定的 VAPID 密钥对（只用于测试，禁止用于生产）。
const (
	testVAPIDPrivateKey = "B6nw-Gjq3wmEFcNzfW70CbJMeuQ_NtJcDTUal3msCwk"
	testVAPIDPublicKey  = "BCFruCrZ-_7_9pxPDpn4sb93ZE3a-PVPVFDa-DQyOw5pY21K8d7eqzQrWS6fND-mryOJp42RmsLXB1rkruhdy_I"
)

// WithoutWebPush 清掉配置里的 VAPID：构造“推送未配置”的用例
// （vapid-key 404、推送静默禁用）。
func WithoutWebPush(cfg *config.Config) {
	cfg.WebPush = config.WebPushConfig{}
}
