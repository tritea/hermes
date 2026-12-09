package model

import (
	"encoding/json"
	"time"
)

// APIToken 是用户创建并命名的长期凭证（system-design 1.1 api_tokens）。
// 本机 Claude Code 用明文上报 hook 事件；服务端只存 secret 的 SHA-256。
// 明文形态是 hermes_<public_id>_<secret>（pkg/crypto），public_id 用于查找。
//
// 值守策略随 Token 行保存（ADR-0007）：WatchMode 是手动开关，
// EventPolicy 是逐事件接入开关（JSON 文本，缺省键视为接入），
// StopHoldSeconds 是一轮工作结束最多挂起的秒数。
type APIToken struct {
	ID              string     `gorm:"column:id;primaryKey;size:36"`
	UserID          string     `gorm:"column:user_id;size:36;index;not null"`
	Name            string     `gorm:"column:name;size:64;not null"`
	PublicID        string     `gorm:"column:public_id;size:16;uniqueIndex;not null"`
	SecretHash      []byte     `gorm:"column:secret_hash;not null"`
	Purpose         string     `gorm:"column:purpose;size:16;not null;default:hooks"`
	WatchMode       bool       `gorm:"column:watch_mode;not null;default:false"`
	EventPolicy     string     `gorm:"column:event_policy;type:text;not null;default:''"`
	StopHoldSeconds int        `gorm:"column:stop_hold_seconds;not null;default:300"`
	LastUsedAt      *time.Time `gorm:"column:last_used_at"`
	LastUsedIP      string     `gorm:"column:last_used_ip;size:64;not null;default:''"`
	RevokedAt       *time.Time `gorm:"column:revoked_at"`
	ExpiresAt       *time.Time `gorm:"column:expires_at"`
	CreatedAt       time.Time  `gorm:"column:created_at;not null"`
}

// TableName 指定表名：api_tokens（system-design 1.1），不采用 GORM 的复数推断。
func (APIToken) TableName() string { return "api_tokens" }

// API Token 的封闭词汇与规则常量（api.md 第 6 节、system-design 第 6 节）。
const (
	// APITokenPurposeHooks 是 v1 的用途：只能上报 hook 事件（ADR-0002）。
	APITokenPurposeHooks = "hooks"
	// APITokenPurposeAgent 是远程代理接入的用途（票 01、ADR-0013）：
	// 只能连代理通道 WS，不得上报 hook 事件。封闭词汇只增不改。
	APITokenPurposeAgent = "agent"
	// APITokenMaxPerUser 是每个用户的有效 Token 数默认上限。
	APITokenMaxPerUser = 20
	// APITokenNameMinChars 与 APITokenNameMaxChars 是名称长度边界（按字符计）。
	APITokenNameMinChars = 1
	APITokenNameMaxChars = 64

	// 值守挂起时长的默认值与取值范围（ADR-0007、ADR-0010）：15 到 600 秒，
	// 默认 300——离开电脑时等通知、打开收件箱并输入指令需要几分钟。
	APITokenStopHoldDefaultSeconds = 300
	APITokenStopHoldMinSeconds     = 15
	APITokenStopHoldMaxSeconds     = 600
)

// APITokenEventKeys 是值守事件接入的封闭键集合（与 hook 路径键一致，api.md
// 第 4 节）：permission-request、stop、user-prompt-submit、session-end。
// 顺序与 api.md 的事件表一致；接口返回的 event_policy 总是包含这四个键。
var APITokenEventKeys = []string{
	HookPathPermissionRequest,
	HookPathStop,
	HookPathUserPromptSubmit,
	HookPathSessionEnd,
}

// IsAPITokenEventKey 报告 key 是否是四个接入事件之一。未知键在写入前拒绝。
func IsAPITokenEventKey(key string) bool {
	switch key {
	case HookPathPermissionRequest, HookPathStop, HookPathUserPromptSubmit, HookPathSessionEnd:
		return true
	}
	return false
}

// IsAPITokenPurpose 报告用途是否在封闭词汇内（hooks、agent）。
// 创建接口的 purpose 字段用它拒绝未知取值。
func IsAPITokenPurpose(purpose string) bool {
	switch purpose {
	case APITokenPurposeHooks, APITokenPurposeAgent:
		return true
	}
	return false
}

// ValidateAPITokenPurpose 校验创建时给出的用途：空串表示缺省 hooks，
// 视为合法；其余按封闭词汇判断，返回问题列表。
func ValidateAPITokenPurpose(purpose string) []FieldIssue {
	if purpose == "" || IsAPITokenPurpose(purpose) {
		return nil
	}
	return []FieldIssue{{Field: "purpose", Rule: "oneof"}}
}

// ValidateAPITokenEventPolicy 校验逐事件接入开关：只接受四个事件键，返回
// 问题列表；空列表表示合法。nil（未给出）视为全部接入。
func ValidateAPITokenEventPolicy(policy map[string]bool) []FieldIssue {
	var issues []FieldIssue
	for key := range policy {
		if !IsAPITokenEventKey(key) {
			issues = append(issues, FieldIssue{Field: "event_policy", Rule: "oneof"})
			break
		}
	}
	return issues
}

// ResolveAPITokenEventPolicy 把存储形态解析成完整策略：四个事件键都出现，
// 缺省键视为接入（true）。未知键忽略——写入前已经校验过，这里只做防御。
func ResolveAPITokenEventPolicy(stored map[string]bool) map[string]bool {
	resolved := make(map[string]bool, len(APITokenEventKeys))
	for _, key := range APITokenEventKeys {
		resolved[key] = true
	}
	for key, enabled := range stored {
		if IsAPITokenEventKey(key) {
			resolved[key] = enabled
		}
	}
	return resolved
}

// ParseAPITokenEventPolicy 解析 event_policy 列的 JSON 文本。空串、畸形
// JSON 或 null 都按“全部接入”处理（失败即退回：配置解析失败不能让 Stop
// 永久挂起或永久静默）。
func ParseAPITokenEventPolicy(raw string) map[string]bool {
	stored := map[string]bool{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &stored); err != nil {
			stored = map[string]bool{}
		}
	}
	return ResolveAPITokenEventPolicy(stored)
}

// MarshalAPITokenEventPolicy 把接入开关编码成 event_policy 列的 JSON 文本。
// nil（未给出）编码成 "{}"，读取时等价于全部接入。
func MarshalAPITokenEventPolicy(policy map[string]bool) (string, error) {
	if policy == nil {
		return "{}", nil
	}
	raw, err := json.Marshal(policy)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// APITokenPolicy 是解析后的值守策略，供 hook 处理链路直接读取
// （票 02 从鉴权拿到的 Token 行调用 Policy()）。
type APITokenPolicy struct {
	WatchMode       bool
	EventPolicy     map[string]bool // 四个事件键齐全；缺省键已补为 true
	StopHoldSeconds int
}

// Policy 返回这条 Token 的完整值守策略。EventPolicy 缺失或畸形时按全部
// 接入处理；StopHoldSeconds 为 0（旧行或异常值）时回落到默认 300。
func (t APIToken) Policy() APITokenPolicy {
	hold := t.StopHoldSeconds
	if hold < APITokenStopHoldMinSeconds || hold > APITokenStopHoldMaxSeconds {
		hold = APITokenStopHoldDefaultSeconds
	}
	return APITokenPolicy{
		WatchMode:       t.WatchMode,
		EventPolicy:     ParseAPITokenEventPolicy(t.EventPolicy),
		StopHoldSeconds: hold,
	}
}

// APITokenPolicyPatch 是一次策略部分更新：非 nil 字段写库。
// EventPolicy 是已编码的 JSON 文本，nil 表示不动这一列。
type APITokenPolicyPatch struct {
	WatchMode       *bool
	EventPolicy     *string
	StopHoldSeconds *int
}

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
// 值守策略的 event_policy 已解析成四个键齐全的布尔映射；purpose 区分
// hook 上报（hooks）与代理接入（agent，票 01）。
type APITokenSummary struct {
	ID              string
	Name            string
	PublicID        string
	Purpose         string
	WatchMode       bool
	EventPolicy     map[string]bool
	StopHoldSeconds int
	CreatedAt       time.Time
	LastUsedAt      *time.Time
	RevokedAt       *time.Time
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

// HookConfigInstructions 是 hook-config 页面的说明文字：用户级与项目级
// 配置放哪里，以及两个附加提醒事件的边界（票 P2-02，只提醒、不决策）。
type HookConfigInstructions struct {
	User    string `json:"user"`
	Project string `json:"project"`
	Extras  string `json:"extras"`
}

// HookConfig 是 GET /tokens/hook-config 的回应数据（api.md 第 6 节）。
// 指定 token_id 时模板只含该 Token 接入的事件；未指定时返回全部事件，
// Note 说明如何按 Token 过滤。
type HookConfig struct {
	PublicURL    string                         `json:"public_url"`
	Note         string                         `json:"note,omitempty"`
	Events       []HookConfigEvent              `json:"events"`
	Hooks        map[string][]HookConfigMatcher `json:"hooks"`
	Timeouts     map[string]int                 `json:"timeouts"`
	Instructions HookConfigInstructions         `json:"instructions"`
}
