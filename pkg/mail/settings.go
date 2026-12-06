package mail

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"

	"git.podcode.net/podcode/hermes/model"
)

// SMTP 运行时覆盖的存储布局（api.md 第 13 节）：system_settings 是通用的
// key/value 表，value 是 JSON 对象；口令按记录级加密后以标准 base64
// 存进 password 键。AAD 分量固定为下面的表名、字段名、记录 ID 与空属主，
// 与别的设置项不会混淆。
const (
	smtpSettingTable       = "system_settings"
	smtpSettingPasswordFld = "smtp_password"
	smtpSettingPasswordKey = "password"
	smtpSettingHostKey     = "host"
	smtpSettingPortKey     = "port"
	smtpSettingUsernameKey = "username"
	smtpSettingFromKey     = "from"
	smtpSettingEncryptKey  = "encryption"
)

// SecretCodec 是记录级加解密能力，由 repository/codec.Codec 实现。
// 接口定义在 pkg/mail，装配层把真实的编码器传进来；services 不接触仓储。
type SecretCodec interface {
	Seal(table, field, recordID, ownerID string, plaintext []byte) ([]byte, error)
	Open(table, field, recordID, ownerID string, blob []byte) ([]byte, error)
}

// SMTPOverrideToSetting 把一份 SMTP 覆盖编码成 system_settings.value：
// 只写非零字段（缺项由发信时回退到配置），口令加密后以 base64 存储。
func SMTPOverrideToSetting(cfg SMTPConfig, codec SecretCodec) (map[string]any, error) {
	value := make(map[string]any, 6)
	if cfg.Host != "" {
		value[smtpSettingHostKey] = cfg.Host
	}
	if cfg.Port > 0 {
		value[smtpSettingPortKey] = cfg.Port
	}
	if cfg.Username != "" {
		value[smtpSettingUsernameKey] = cfg.Username
	}
	if cfg.From != "" {
		value[smtpSettingFromKey] = cfg.From
	}
	if cfg.Encryption != "" {
		value[smtpSettingEncryptKey] = cfg.Encryption
	}
	if cfg.Password != "" {
		if codec == nil {
			return nil, fmt.Errorf("SMTP 口令需要记录级加密，但编码器未注入")
		}
		blob, err := codec.Seal(smtpSettingTable, smtpSettingPasswordFld,
			model.SystemSettingKeySMTP, "", []byte(cfg.Password))
		if err != nil {
			return nil, fmt.Errorf("failed to seal SMTP password: %w", err)
		}
		value[smtpSettingPasswordKey] = base64.StdEncoding.EncodeToString(blob)
	}
	return value, nil
}

// SMTPOverrideFromSetting 解码 system_settings.value 里的 SMTP 覆盖。
// 第二个返回值报告是否真的存在覆盖字段（全空或 nil 表示没有）。
func SMTPOverrideFromSetting(value map[string]any, codec SecretCodec) (SMTPConfig, bool, error) {
	if value == nil {
		return SMTPConfig{}, false, nil
	}
	cfg := SMTPConfig{
		Host:       stringValue(value[smtpSettingHostKey]),
		Port:       intValue(value[smtpSettingPortKey]),
		Username:   stringValue(value[smtpSettingUsernameKey]),
		From:       stringValue(value[smtpSettingFromKey]),
		Encryption: stringValue(value[smtpSettingEncryptKey]),
	}
	rawPassword := stringValue(value[smtpSettingPasswordKey])
	if rawPassword != "" {
		if codec == nil {
			return SMTPConfig{}, false, fmt.Errorf("SMTP 口令是密文，但编码器未注入")
		}
		blob, err := base64.StdEncoding.DecodeString(rawPassword)
		if err != nil {
			return SMTPConfig{}, false, fmt.Errorf("SMTP 口令密文不是合法 base64: %w", err)
		}
		plain, err := codec.Open(smtpSettingTable, smtpSettingPasswordFld,
			model.SystemSettingKeySMTP, "", blob)
		if err != nil {
			return SMTPConfig{}, false, fmt.Errorf("failed to open SMTP password: %w", err)
		}
		cfg.Password = string(plain)
	}
	hasOverride := cfg.Host != "" || cfg.Port > 0 || cfg.Username != "" ||
		cfg.From != "" || cfg.Encryption != "" || cfg.Password != ""
	return cfg, hasOverride, nil
}

// MergeSMTP 合并配置与覆盖：覆盖里的非空字段胜出，缺项回退到配置。
func MergeSMTP(base, override SMTPConfig) SMTPConfig {
	merged := base
	if override.Host != "" {
		merged.Host = override.Host
	}
	if override.Port > 0 {
		merged.Port = override.Port
	}
	if override.Username != "" {
		merged.Username = override.Username
	}
	if override.Password != "" {
		merged.Password = override.Password
	}
	if override.From != "" {
		merged.From = override.From
	}
	if override.Encryption != "" {
		merged.Encryption = override.Encryption
	}
	return merged
}

// SMTPConfigured 报告一份 SMTP 配置是否足以发信（与配置校验同一口径：
// host 与 from 必填，端口与加密方式另有取值约束）。
func SMTPConfigured(cfg SMTPConfig) bool {
	return cfg.Host != "" && cfg.From != ""
}

// stringValue 把 JSON 解出来的值转成字符串；类型不符按空串处理。
func stringValue(v any) string {
	s, _ := v.(string)
	return s
}

// intValue 把 JSON 数值转成 int：GORM 的 JSON 序列化读回来通常是
// float64，手工构造的 map 也可能是 int 或 json.Number。
func intValue(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0
		}
		return int(i)
	case string:
		i, err := strconv.Atoi(n)
		if err != nil {
			return 0
		}
		return i
	default:
		return 0
	}
}
