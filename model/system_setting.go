package model

import "time"

// SystemSetting 是一条系统设置（system-design 1.3 system_settings）：
// key-value，value 是 JSON 对象。v1 只有 registration_mode 一项。
type SystemSetting struct {
	Key       string         `gorm:"column:key;primaryKey;size:64"`
	Value     map[string]any `gorm:"column:value;serializer:json;type:json;not null"`
	UpdatedAt time.Time      `gorm:"column:updated_at;not null"`
	UpdatedBy string         `gorm:"column:updated_by;size:36;not null;default:''"`
	CreatedAt time.Time      `gorm:"column:created_at;not null"`
}

// TableName 指定表名：system_settings（system-design 1.3）。
func (SystemSetting) TableName() string { return "system_settings" }

// SystemSettingKeyRegistrationMode 是注册开关的设置键（api.md 第 11 节）。
const SystemSettingKeyRegistrationMode = "registration_mode"

// SystemSettingKeySMTP 是 SMTP 运行时覆盖的设置键（api.md 第 13 节）：
// value 是 JSON 对象，口令字段按记录级加密后以 base64 存进 value。
const SystemSettingKeySMTP = "smtp"

// 注册方式的取值（api.md 第 11 节）：v1 只实现 open 与 closed，
// invite 为以后的版本保留——校验入口接受它进封闭词汇，
// 但管理接口不接受把它设为当前值。
const (
	RegistrationModeOpen   = "open"
	RegistrationModeClosed = "closed"
	RegistrationModeInvite = "invite"
)

// registrationModes 是注册方式的封闭词汇。
var registrationModes = map[string]bool{
	RegistrationModeOpen:   true,
	RegistrationModeClosed: true,
	RegistrationModeInvite: true,
}

// IsValidRegistrationMode 报告取值是否在封闭词汇内（invite 在内，
// 只是不可设置为当前值）。
func IsValidRegistrationMode(mode string) bool {
	return registrationModes[mode]
}

// IsSettableRegistrationMode 报告取值能否被管理员设置为当前值：
// v1 只有 open 与 closed（api.md 第 11 节）。
func IsSettableRegistrationMode(mode string) bool {
	return mode == RegistrationModeOpen || mode == RegistrationModeClosed
}

// RegistrationModeOf 从设置的 value 里取注册方式；缺省或不在封闭词汇内
// 一律按 closed（失败即关：注册开关宁可多关不可多开）。
func RegistrationModeOf(value map[string]any) string {
	if value == nil {
		return RegistrationModeClosed
	}
	mode, _ := value["mode"].(string)
	if !IsValidRegistrationMode(mode) {
		return RegistrationModeClosed
	}
	return mode
}

// AdminUserView 是管理员用户列表与状态更新回应里的一行
// （api.md 第 11 节）：永远不含口令散列与设置。
type AdminUserView struct {
	ID          string     `json:"id"`
	Email       string     `json:"email"`
	Role        string     `json:"role"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	LastLoginAt *time.Time `json:"last_login_at"`
	// Quota 是额度覆盖（api.md 第 11 节 quota 接口的回应字段）：
	// nil 表示跟全局默认。
	QuotaMaxTokens *int `json:"max_tokens"`
	QuotaMaxHolds  *int `json:"max_holds"`
}

// AdminUserFilter 是管理员用户列表的过滤与分页参数（api.md 第 11 节
// GET /admin/users?q=&status=&page&limit）。Q 按邮箱子串匹配；Status
// 为空表示全部。类型在 model：services 与 repository 都要用它，
// services 不得依赖 repository（architecture.md 第 4 节）。
type AdminUserFilter struct {
	Q      string
	Status string
	Page   int
	Limit  int
}

// QuotaPatch 是一次额度调整（api.md 第 11 节 PATCH /admin/users/{id}/quota）：
// MaxTokens/MaxHolds 非 nil 落值；Clear 布尔显式清空该列（跟全局默认）。
// 同一个键 Set 与 Clear 互斥，传输层构造时保证。
type QuotaPatch struct {
	MaxTokens      *int
	MaxHolds       *int
	ClearMaxTokens bool
	ClearMaxHolds  bool
}

// AdminStats 是汇总统计（api.md 第 11 节 GET /admin/stats）：
// 用户数、请求数、当前挂起数。
type AdminStats struct {
	TotalUsers    int64 `json:"users"`
	TotalRequests int64 `json:"requests"`
	PendingHolds  int64 `json:"pending_holds"`
}

// AuditTargetSystemSetting 是系统设置的审计目标类型：注册开关等
// 全站范围的改动目标是设置项本身。
const AuditTargetSystemSetting = "system_setting"

// ClaudeSessionView 是会话列表与详情的视图载荷：会话行加上来源
// Token 的名字（ticket 14，api.md 第 8 节）。由 repository 拼装；
// 票 06 起由 services/sessions 在读时补 pending 计数与校正后的状态
// （PendingRequests 与 ClaudeSession.State，读视图层校正，不改库）。
type ClaudeSessionView struct {
	ClaudeSession ClaudeSession

	TokenName string // 上报 Token 的名字（经会话唯一键的 api_token_id 追溯）
	// TokenPurpose 是上报 Token 的用途（票 02）：agent 即远程会话（web 按
	// source=agent 显示“对话”页签），hooks 即本机上报的会话。读视图补齐。
	TokenPurpose string
	// PendingRequests 是该会话仍处 pending 的请求行数（票 06）：该用户、
	// 该会话、status=pending 的行数，不含终态；值守等待中的提醒不算。
	// 读视图层补齐，库里没有对应列。
	PendingRequests int64
	// FollowSessionID 是只读跟随行（票 65）：仅本机对话行在详情读取时补齐
	// 其跟随行 ID，没有跟随行为空串；读视图层补齐，库里没有对应列。
	FollowSessionID string
	// Interject 是插话（票 67）的详情块：仅只读形态的页面行非 nil
	// （本机行或只读跟随行）；代理行（view_only=false）为 nil，不适用。
	// 读视图层拼装，库里没有对应列。
	Interject *InterjectView
	// Conversation 是对话的读取模型（票 68）：详情读取时补齐，把同一会话
	// 键下的网页行与本机行归成一条对话（任一行 ID 打开得到同一份块）。
	// 读视图层拼装，库里没有对应列。
	Conversation *ConversationView
}
