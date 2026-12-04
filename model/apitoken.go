package model

import "time"

// APIToken 是用户创建并命名的长期凭证（system-design 1.1 api_tokens）。
// 本机 Claude Code 用明文上报 hook 事件；服务端只存 secret 的 SHA-256。
// 明文形态是 hermes_<public_id>_<secret>（pkg/crypto），public_id 用于查找。
type APIToken struct {
	ID         string     `gorm:"column:id;primaryKey;size:36"`
	UserID     string     `gorm:"column:user_id;size:36;index;not null"`
	Name       string     `gorm:"column:name;size:64;not null"`
	PublicID   string     `gorm:"column:public_id;size:16;uniqueIndex;not null"`
	SecretHash []byte     `gorm:"column:secret_hash;not null"`
	Purpose    string     `gorm:"column:purpose;size:16;not null;default:hooks"`
	LastUsedAt *time.Time `gorm:"column:last_used_at"`
	LastUsedIP string     `gorm:"column:last_used_ip;size:64;not null;default:''"`
	RevokedAt  *time.Time `gorm:"column:revoked_at"`
	ExpiresAt  *time.Time `gorm:"column:expires_at"`
	CreatedAt  time.Time  `gorm:"column:created_at;not null"`
}

// TableName 指定表名：api_tokens（system-design 1.1），不采用 GORM 的复数推断。
func (APIToken) TableName() string { return "api_tokens" }

// API Token 的封闭词汇与规则常量（api.md 第 6 节、system-design 第 6 节）。
const (
	// APITokenPurposeHooks 是 v1 唯一的用途：只能上报 hook 事件（ADR-0002）。
	APITokenPurposeHooks = "hooks"
	// APITokenMaxPerUser 是每个用户的有效 Token 数默认上限。
	APITokenMaxPerUser = 20
	// APITokenNameMinChars 与 APITokenNameMaxChars 是名称长度边界（按字符计）。
	APITokenNameMinChars = 1
	APITokenNameMaxChars = 64
)

// ValidateAPITokenName 校验名称的入口规则（api.md 第 6 节：1 到 64 个字符），
// 返回问题列表；空列表表示合法。字符按 Unicode 字符数（rune）计。
func ValidateAPITokenName(name string) []FieldIssue {
	var issues []FieldIssue
	n := len([]rune(name))
	if n < APITokenNameMinChars {
		issues = append(issues, FieldIssue{Field: "name", Rule: "min"})
	}
	if n > APITokenNameMaxChars {
		issues = append(issues, FieldIssue{Field: "name", Rule: "max"})
	}
	return issues
}

// IsAPITokenValid 报告一条 Token 在 at 时刻是否仍有效：
// 未吊销且未过期。列表与鉴权共用这一条判断。
func (t APIToken) IsAPITokenValid(at time.Time) bool {
	return t.RevokedAt == nil && (t.ExpiresAt == nil || t.ExpiresAt.After(at))
}

// APITokenSummary 是列表里的一条（api.md 第 6 节）：永远不含明文与散列。
type APITokenSummary struct {
	ID         string
	Name       string
	PublicID   string
	CreatedAt  time.Time
	LastUsedAt *time.Time
	RevokedAt  *time.Time
}

// IssuedAPIToken 是创建的结果：记录加只在这一次出现的明文。
// Plaintext 由创建方拼成 hermes_<public_id>_<secret>，服务端不保存。
type IssuedAPIToken struct {
	Token     APIToken
	Plaintext string
}

// HookConfigEvent 是 hook-config 里的一组事件：路径键、显示名与是否必需。
type HookConfigEvent struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Required bool   `json:"required"`
}

// HookConfigHook 是模板里的一个 hook 对象（api.md 第 4 节）：
// Authorization 用占位符，由页面用创建时拿到的明文替换。
type HookConfigHook struct {
	Type    string            `json:"type"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
	Timeout int               `json:"timeout"`
}

// HookConfigMatcher 是模板里的一个匹配组：Claude Code 配置的形态。
type HookConfigMatcher struct {
	Hooks []HookConfigHook `json:"hooks"`
}

// HookConfigInstructions 是两段说明文字：用户级与项目级配置放哪里。
type HookConfigInstructions struct {
	User    string `json:"user"`
	Project string `json:"project"`
}

// HookConfig 是 GET /tokens/hook-config 的回应数据（api.md 第 6 节）。
type HookConfig struct {
	PublicURL    string                         `json:"public_url"`
	Events       []HookConfigEvent              `json:"events"`
	Hooks        map[string][]HookConfigMatcher `json:"hooks"`
	Timeouts     map[string]int                 `json:"timeouts"`
	Instructions HookConfigInstructions         `json:"instructions"`
}
