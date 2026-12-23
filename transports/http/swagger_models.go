// Swagger 文档用的响应形态：只服务于文档生成（swag init 读取这里的
// 结构体与 JSON 标签），处理器不引用它们。字段以 api.md 为准，与处理器
// 的 gin.H 一致；对应形态的断言在 *_flow_test.go（黑盒用例锁住形状，
// 防止文档类型与实际响应漂移）。
package http

import "time"

// LoginResponse 是 login 的 data（api.md 第 5 节：200，同 refresh）。
type LoginResponse struct {
	AccessToken  string      `json:"access_token" example:"eyJhbGciOiJIUzI1NiJ9…"`
	RefreshToken string      `json:"refresh_token" example:"8J6s…"`
	ExpiresIn    int64       `json:"expires_in" example:"7200"`
	User         UserPayload `json:"user"`
}

// VerifyEmailResponse 是 verify-email 的 data：验证后直接登录，
// 不带 expires_in（api.md 第 5 节）。
type VerifyEmailResponse struct {
	AccessToken  string      `json:"access_token"`
	RefreshToken string      `json:"refresh_token"`
	User         UserPayload `json:"user"`
}

// UserPayload 是 user 的形态（api.md 第 5 节）：id、email、role、status、
// email_verified、created_at、settings。
type UserPayload struct {
	ID            string          `json:"id"`
	Email         string          `json:"email"`
	Role          string          `json:"role" example:"user" enums:"user,admin"`
	Status        string          `json:"status" example:"active" enums:"pending,active,disabled"`
	EmailVerified bool            `json:"email_verified"`
	CreatedAt     time.Time       `json:"created_at"`
	Settings      SettingsPayload `json:"settings"`
}

// SettingsPayload 是 settings 的形态（api.md 第 5、10 节）。
// presence_seconds 已随 ADR-0007 移除，不再返回。
type SettingsPayload struct {
	NotifyEmail          bool     `json:"notify_email"`
	NotifyPush           bool     `json:"notify_push"`
	NotifyHourlyCap      int      `json:"notify_hourly_cap" example:"30"`
	GraceSeconds         int      `json:"grace_seconds" example:"15"`
	WaitSeconds          int      `json:"wait_seconds" example:"300"`
	FollowupSeconds      int      `json:"followup_seconds" example:"60"`
	DenyOnTimeout        bool     `json:"deny_on_timeout"`
	DenyMessage          string   `json:"deny_message"`
	InstructionTTLHours  int      `json:"instruction_ttl_hours" example:"72"`
	Locale               string   `json:"locale" example:"zh-CN"`
	QuietStart           string   `json:"quiet_start" example:"23:00"`
	QuietEnd             string   `json:"quiet_end" example:"08:00"`
	QuietTZ              string   `json:"quiet_tz" example:"Asia/Shanghai"`
	MutedTokenIDs        []string `json:"muted_token_ids"`
	NearTimeoutReminder  bool     `json:"near_timeout_reminder"`
	RejectTemplates      []string `json:"reject_templates"`
	InstructionTemplates []string `json:"instruction_templates"`
	// 一轮结束提醒的在场阈值（票 14）：轮结束距最后一条 user 消息超过该
	// 分钟数才提醒；0 = 每轮都提醒。
	TurnNoticeIdleMinutes int `json:"turn_notice_idle_minutes" example:"10"`
}

// SessionItem 是登录列表里的一条（api.md 第 5 节）。
type SessionItem struct {
	ID         string    `json:"id"`
	UserAgent  string    `json:"user_agent"`
	IP         string    `json:"ip"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	IsCurrent  bool      `json:"is_current"`
}

// CreateTokenResponse 是创建 API Token 的 data：token 是明文，
// 只在这里出现一次（api.md 第 6 节）。
type CreateTokenResponse struct {
	ID        string    `json:"id"`
	Name      string    `json:"name" example:"工作笔记本"`
	Token     string    `json:"token" example:"hermes_EUqV5NZ2Zy3T_6W9GU9cyTyWgAaUupBB1uq7RUBouXvJ_elcME08h"`
	CreatedAt time.Time `json:"created_at"`
}

// APITokenItem 是 Token 列表与策略更新回应里的一条：永远没有明文
// （api.md 第 6 节）。event_policy 总是补齐四个事件键，缺省视为接入；
// purpose 区分 hook 上报（hooks）与代理接入（agent，票 01）。
type APITokenItem struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	PublicID        string          `json:"public_id" example:"EUqV5NZ2Zy3T"`
	Purpose         string          `json:"purpose" example:"hooks" enums:"hooks,agent"`
	WatchMode       bool            `json:"watch_mode"`
	EventPolicy     map[string]bool `json:"event_policy"`
	StopHoldSeconds int             `json:"stop_hold_seconds" example:"300"`
	CreatedAt       time.Time       `json:"created_at"`
	LastUsedAt      *time.Time      `json:"last_used_at"`
	RevokedAt       *time.Time      `json:"revoked_at"`
}

// HealthResponse 是健康探针的响应：不带包络，路径不带 /api/v1 前缀
// （api.md 第 12 节）。
type HealthResponse struct {
	Status string `json:"status" example:"ok" enums:"ok,ready,unavailable"`
}

// MeResponse 是 GET /auth/me 的 data：{user}。
type MeResponse struct {
	User UserPayload `json:"user"`
}

// HookConfigResponse 是 GET /tokens/hook-config 的 data。形态就是
// model.HookConfig（带 JSON 标签），注解直接引用它。

// 请求体形态：绑定层只要求必填，业务规则在服务层（swagger 只描述字段）。

// RegisterRequest 是注册与登录的请求体（api.md 第 5 节）。
type RegisterRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// EmailRequest 是只带邮箱的请求体：重发验证码与找回密码。
type EmailRequest struct {
	Email string `json:"email"`
}

// StepUpVerifyRequest 是邮箱安全验证的请求体（票 26；票 78 加可选记住天数）。
type StepUpVerifyRequest struct {
	Code string `json:"code" example:"123456"`
	// RememberDays 是「N 天内不再要求」的档位（票 78，可选）：1–7 在本次
	// 登录会话内 N 天不再要求；0/缺省维持 30 分钟滑动窗；超过 7 服务端
	// 收敛为 7，负数按 0；主动上锁后立即失效。
	RememberDays int `json:"remember_days,omitempty" example:"7"`
}

// StepUpStatusPayload 是邮箱安全验证状态（票 26）：required 表示服务端
// 是否启用守卫；unlocked 是当前登录是否已解锁。
type StepUpStatusPayload struct {
	Required    bool    `json:"required"`
	Unlocked    bool    `json:"unlocked"`
	ExpiresAt   *string `json:"expires_at"`
	LockedUntil *string `json:"locked_until"`
	RetryAfter  int64   `json:"retry_after"`
}

// VerifyEmailRequest 是验证邮箱的请求体。
type VerifyEmailRequest struct {
	Email string `json:"email"`
	Code  string `json:"code"`
}

// RefreshRequest 是续期与退出的请求体。
type RefreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

// VerifyRegionRequest 是异地登录验证（票 25）的请求体。
type VerifyRegionRequest struct {
	ChallengeToken string `json:"challenge_token"`
	Code           string `json:"code" example:"123456"`
}

// ResendRegionRequest 是异地登录验证码重发的请求体（票 25）。
type ResendRegionRequest struct {
	ChallengeToken string `json:"challenge_token"`
}

// ResetPasswordRequest 是重置口令的请求体。
type ResetPasswordRequest struct {
	Token       string `json:"token"`
	NewPassword string `json:"new_password"`
}

// ChangePasswordRequest 是修改口令的请求体。
type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// CreateTokenRequest 是创建 API Token 的请求体：名称 1 到 64 个字符；
// 用途 purpose 可选（hooks|agent，缺省 hooks，票 01）；值守策略可选，
// 缺省 watch_mode=false、全部事件接入、挂起 300 秒。
type CreateTokenRequest struct {
	Name            string          `json:"name"`
	Purpose         string          `json:"purpose" example:"hooks" enums:"hooks,agent"`
	WatchMode       *bool           `json:"watch_mode"`
	EventPolicy     map[string]bool `json:"event_policy"`
	StopHoldSeconds *int            `json:"stop_hold_seconds" example:"300"`
}

// UpdateTokenPolicyRequest 是 PATCH /tokens/{id} 的请求体：非 nil 字段生效，
// 至少给出一个。event_policy 是整张接入映射的替换值，缺省键视为接入。
type UpdateTokenPolicyRequest struct {
	WatchMode       *bool           `json:"watch_mode"`
	EventPolicy     map[string]bool `json:"event_policy"`
	StopHoldSeconds *int            `json:"stop_hold_seconds" example:"60"`
}

// EmptyResponse 是恒定回应 {}（api.md 第 5 节：注册、重发验证码、
// 找回密码三个接口无论邮箱是否存在，回应都一样）。
type EmptyResponse struct {
}

// HookResponseDoc 是 hook 接收接口的回应形态（api.md 第 4 节的回应表）：
// 不带回决定是空对象 {}；带决定的形态由服务端按请求构造（ADR-0004），
// 随票 07、票 10 逐项出现，文档随实现更新。
type HookResponseDoc struct {
}

// DecisionBodyDoc 是决策请求体（api.md 第 7 节，按请求类型区分）。
type DecisionBodyDoc struct {
	Type      string            `json:"type"`
	Message   *string           `json:"message,omitempty"`
	Interrupt bool              `json:"interrupt,omitempty"`
	Answers   map[string]string `json:"answers,omitempty"`
}

// DecisionResultDoc 是提交决策的回应（api.md 第 7 节）。
type DecisionResultDoc struct {
	Status         string `json:"status"`
	ResponseStatus string `json:"response_status"`
}

// RequestsListDoc 是请求列表的回应壳（分页 meta 见包络）。
type RequestsListDoc struct {
	Items []RequestSummaryDoc `json:"items"`
}

// RequestSummaryDoc 是请求列表条目。
type RequestSummaryDoc struct {
	ID          string            `json:"id"`
	Kind        string            `json:"kind"`
	Status      string            `json:"status"`
	ToolName    string            `json:"tool_name"`
	Summary     string            `json:"summary"`
	CreatedAt   string            `json:"created_at"`
	WaitUntil   *string           `json:"wait_until"`
	SecondsLeft int               `json:"seconds_left"`
	Session     RequestSessionDoc `json:"session"`
	Token       RequestTokenDoc   `json:"token"`
}

// RequestDetailDoc 是请求详情（api.md 第 7 节详情形态）。
type RequestDetailDoc struct {
	RequestSummaryDoc
	RiskFlags      []string     `json:"risk_flags"`
	Content        ContentDoc   `json:"content"`
	Decision       *DecisionDoc `json:"decision"`
	ResponseStatus string       `json:"response_status"`
}

// ContentDoc 是请求正文的文档占位：permission 是原始 tool_input，
// question 是 {questions:[...]}，plan 是 {plan:"..."}。
type ContentDoc struct {
	// 原始 JSON 形态随 kind 变化，文档只给外壳。
}

// DecisionDoc 是请求结束后的决策记录视图。
type DecisionDoc struct {
	Type    string            `json:"type"`
	Via     string            `json:"via"`
	Message string            `json:"message,omitempty"`
	Answers map[string]string `json:"answers,omitempty"`
}

// RequestSessionDoc 是详情里的会话摘要。title / short_key / sub_agent 是
// 会话短标识三元组（票 02）：REST 列表、详情与 request.created 载荷同形。
type RequestSessionDoc struct {
	ID          string `json:"id"`
	ProjectName string `json:"project_name"`
	CWD         string `json:"cwd"`
	State       string `json:"state"`
	Title       string `json:"title"`
	ShortKey    string `json:"short_key"`
	SubAgent    bool   `json:"sub_agent"`
}

// RequestTokenDoc 是详情里的来源 Token 摘要。
type RequestTokenDoc struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// InstructionItem 是指令对象（api.md 第 8 节）：REST 列表、创建回应与
// instruction.updated 事件载荷同一条视图路径（model.InstructionViewOf）。
type InstructionItem struct {
	ID           string  `json:"id"`
	Body         string  `json:"body"`
	Status       string  `json:"status" example:"queued" enums:"queued,delivered,expired,cancelled"`
	CreatedVia   string  `json:"created_via" example:"web" enums:"web,api"`
	OnStop       bool    `json:"on_stop" example:"true"`
	OnPrompt     bool    `json:"on_prompt" example:"false"`
	CreatedAt    string  `json:"created_at"`
	DeliveredAt  *string `json:"delivered_at"`
	DeliveredVia string  `json:"delivered_via" example:"prompt_submit" enums:",followup,turn_end,prompt_submit,inbox"`
}

// NoticesListDoc 是提醒列表的回应壳（分页 meta 见包络）。
type NoticesListDoc struct {
	Items []NoticeItemDoc `json:"items"`
}

// NoticeItemDoc 是提醒列表条目（api.md 第 7 节）：body 是解密后的正文，
// 到期清理置空后是空串。session 是会话摘要块（票 03）：与会话行一并带出，
// 会话行被到期清理后块里只带 id（exists=false）。
type NoticeItemDoc struct {
	ID          string           `json:"id"`
	Kind        string           `json:"kind" example:"turn_finished" enums:"turn_finished"`
	Title       string           `json:"title" example:"hermes"`
	Body        string           `json:"body"`
	ReadAt      *string          `json:"read_at"`
	HoldEndedAt *string          `json:"hold_ended_at"`
	CreatedAt   string           `json:"created_at"`
	SessionID   string           `json:"session_id"`
	Session     NoticeSessionDoc `json:"session"`
}

// NoticeSessionDoc 是提醒携带的会话摘要块（票 03）：REST 条目与
// notice.created 载荷同形。
type NoticeSessionDoc struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	ShortKey    string `json:"short_key"`
	SubAgent    bool   `json:"sub_agent"`
	Exists      bool   `json:"exists"`
}

// NoticeSummaryDoc 是提醒的摘要视图（api.md 第 9 节 notice.created 的
// payload：不含正文）。事件载荷由 model.NoticeSummaryOf 拼，形态一致。
type NoticeSummaryDoc struct {
	ID          string           `json:"id"`
	SessionID   string           `json:"session_id"`
	Kind        string           `json:"kind" example:"turn_finished" enums:"turn_finished"`
	Title       string           `json:"title"`
	Session     NoticeSessionDoc `json:"session"`
	ReadAt      *string          `json:"read_at"`
	HoldEndedAt *string          `json:"hold_ended_at"`
	CreatedAt   string           `json:"created_at"`
}

// PatchSettingsRequest 是部分更新设置的请求体（api.md 第 10 节）：
// 指针字段区分“没给”与“零值”，至少给出一个字段。
type PatchSettingsRequest struct {
	NotifyEmail           *bool     `json:"notify_email"`
	NotifyPush            *bool     `json:"notify_push"`
	NotifyHourlyCap       *int      `json:"notify_hourly_cap" example:"30"`
	GraceSeconds          *int      `json:"grace_seconds" example:"15"`
	WaitSeconds           *int      `json:"wait_seconds" example:"300"`
	FollowupSeconds       *int      `json:"followup_seconds" example:"60"`
	DenyOnTimeout         *bool     `json:"deny_on_timeout"`
	DenyMessage           *string   `json:"deny_message"`
	InstructionTTLHours   *int      `json:"instruction_ttl_hours" example:"72"`
	Locale                *string   `json:"locale" example:"zh-CN"`
	RejectTemplates       *[]string `json:"reject_templates"`
	InstructionTemplates  *[]string `json:"instruction_templates"`
	TurnNoticeIdleMinutes *int      `json:"turn_notice_idle_minutes" example:"10"`
}

// VapidKeyDoc 是 GET /push/vapid-key 的回应：VAPID 公钥（base64url），
// 前端转成 Uint8Array 作 applicationServerKey。
type VapidKeyDoc struct {
	PublicKey string `json:"public_key"`
}

// PushSubscriptionRequest 是推送订阅的请求体（api.md 第 10 节）。
type PushSubscriptionRequest struct {
	Endpoint string               `json:"endpoint"`
	Keys     PushSubscriptionKeys `json:"keys"`
}

// PushSubscriptionKeys 是订阅里的浏览器密钥。
type PushSubscriptionKeys struct {
	P256DH string `json:"p256dh"`
	Auth   string `json:"auth"`
}

// UnsubscribeRequest 是撤销订阅的请求体：按 endpoint 定位。
type UnsubscribeRequest struct {
	Endpoint string `json:"endpoint"`
}

// —— 管理员接口的文档形态（api.md 第 11 节，票 14） ——

// AdminSetStatusDoc 是 PATCH /admin/users/{id} 的请求体。
type AdminSetStatusDoc struct {
	Status string `json:"status" example:"disabled" enums:"active,disabled"`
}

// AdminQuotaDoc 是 PATCH /admin/users/{id}/quota 的请求体：
// 键缺席不动，显式 null 跟全局默认。
type AdminQuotaDoc struct {
	MaxTokens *int `json:"max_tokens" example:"10"`
	MaxHolds  *int `json:"max_holds" example:"15"`
}

// AdminSettingsDoc 是 GET/PATCH /admin/settings 的形态。
type AdminSettingsDoc struct {
	RegistrationMode string `json:"registration_mode" example:"open" enums:"open,closed"`
}

// AdminStatsDoc 是 GET /admin/stats 的回应（api.md 第 11 节）。
type AdminStatsDoc struct {
	Users        int64 `json:"users"`
	Requests     int64 `json:"requests"`
	PendingHolds int64 `json:"pending_holds"`
}

// AdminUserDoc 是管理员用户条目（api.md 第 11 节）。
type AdminUserDoc struct {
	ID          string     `json:"id"`
	Email       string     `json:"email"`
	Role        string     `json:"role" example:"user" enums:"user,admin"`
	Status      string     `json:"status" example:"active" enums:"pending,active,disabled"`
	CreatedAt   time.Time  `json:"created_at"`
	LastLoginAt *time.Time `json:"last_login_at"`
	MaxTokens   *int       `json:"max_tokens"`
	MaxHolds    *int       `json:"max_holds"`
}

// AdminUsersPageDoc 是用户列表的回应壳（分页 meta 见包络）。
type AdminUsersPageDoc struct {
	Items []AdminUserDoc `json:"items"`
}

// AdminAuditItemDoc 是审计条目（api.md 第 11 节）：只有元数据，不含 meta。
type AdminAuditItemDoc struct {
	Action     string    `json:"action" example:"admin.quota_changed"`
	TargetType string    `json:"target_type" example:"user"`
	TargetID   string    `json:"target_id"`
	IP         string    `json:"ip"`
	CreatedAt  time.Time `json:"created_at"`
}

// AdminAuditPageDoc 是审计列表的回应壳（分页 meta 见包络）。
type AdminAuditPageDoc struct {
	Items []AdminAuditItemDoc `json:"items"`
}

// —— 会话视图接口的文档形态（api.md 第 8 节，票 14） ——

// SessionViewDoc 是会话列表条目（api.md 第 8 节）。display_name /
// short_key / sub_agent 是会话短标识三元组（票 02）：display_name 标题
// 优先（没有标题用项目名），short_key 取标识末 4 位，sub_agent 标记
// 子代理行。state 是读视图校正后的值（票 06）：有 pending 请求就是
// waiting；ended_at 非空就是 ended；存的是 waiting 但已无 pending 就是
// running；其余照存值——校正只影响回应，不改库、不发 session.updated。
type SessionViewDoc struct {
	ID string `json:"id"`
	// State 是校正后的状态（票 06，spec 4.4）：读视图层按 pending 计数与
	// ended_at 重算，库里状态机不变。
	State string `json:"state" example:"running" enums:"running,waiting,idle,ended"`
	// SessionKey 是 claude 会话键（票 15，spec 决策 21）：web 工作台对
	// hook 会话的分叉续开按它调 POST /agent/sessions/resume（服务端按会
	// 话键反查源行）。给人对照的短标识取它的末 4 位。
	SessionKey string `json:"session_key"`
	// PendingRequests 是该会话仍处 pending 的请求行数（票 06）：不含
	// 终态、不含他人、不含值守等待中的提醒，没有就是 0。
	PendingRequests int64  `json:"pending_requests"`
	TokenName       string `json:"token_name"`
	ProjectName     string `json:"project_name"`
	CWD             string `json:"cwd"`
	Model           string `json:"model"`
	// Effort 是推理强度（票 58，--effort 原样值；空 = 不指定）。
	Effort      string     `json:"effort"`
	LastEventAt *time.Time `json:"last_event_at"`
	CreatedAt   time.Time  `json:"created_at"`
	DisplayName string     `json:"display_name"`
	ShortKey    string     `json:"short_key"`
	SubAgent    bool       `json:"sub_agent"`
}

// SessionsPageDoc 是会话列表的回应壳（分页 meta 见包络）。
type SessionsPageDoc struct {
	Items []SessionViewDoc `json:"items"`
}

// SessionDetailDoc 是会话详情：列表条目加排队指令数。state 与
// pending_requests 的读视图校正与列表一致（票 06）。
type SessionDetailDoc struct {
	SessionViewDoc
	QueuedInstructions int64      `json:"queued_instructions"`
	FirstSeenAt        time.Time  `json:"first_seen_at"`
	EndedAt            *time.Time `json:"ended_at"`
	// ViewOnly 标记只读跟随行（票 65）；FollowSessionID 仅本机行：其跟随行
	// ID，没有为 null。
	ViewOnly        bool    `json:"view_only"`
	FollowSessionID *string `json:"follow_session_id"`
	// Interject 是插话块（票 67）：只读形态的页面行非 null；代理行为 null。
	Interject *InterjectViewDoc `json:"interject"`
	// Conversation 是对话读取模型块（票 68 §2.3）。
	Conversation *ConversationDetailDoc `json:"conversation"`
}

// InterjectViewDoc 是会话详情的 interject 块（票 67）：enabled=true 表示能
// 留话；local_session_id 是插话挂靠的本机行 ID；state 是本机行校正后的状
// 态；hold_until 是值守挂起的截止时刻（null 表示不在挂起中）；hold_notice_id
// 是"结束等待"要用的提醒 ID。
type InterjectViewDoc struct {
	Enabled        bool       `json:"enabled"`
	LocalSessionID *string    `json:"local_session_id"`
	State          *string    `json:"state" enums:"running,waiting,idle,ended"`
	HoldUntil      *time.Time `json:"hold_until"`
	HoldNoticeID   *string    `json:"hold_notice_id"`
}

// AgentInterjectRequestDoc 是 POST /agent/sessions/interject 的请求体
// （票 67）：session_id 是页面上的行 ID（本机行或只读跟随行都行）。
type AgentInterjectRequestDoc struct {
	SessionID string          `json:"session_id" example:"3f1c2a9e-7d4b-4e2a-9f00-1a2b3c4d5e6f"`
	AgentID   string          `json:"agent_id" example:"a1b2c3d4e5f6"`
	Text      string          `json:"text" example:"把失败的用例修一下" minLength:"1" maxLength:"9000"`
	Auth      *CommandAuthDoc `json:"auth"`
}

// AgentSayRequestDoc 是 POST /agent/conversations/{id}/say 的请求体（票 73）：
// 路径 {id} 是对话任一成员行 ID；send_auth 与 interject_auth 是两份独立
// 签名信封（都可省略，服务器按选路只用其中一份；形状同 CommandAuth）。
type AgentSayRequestDoc struct {
	Text           string          `json:"text" example:"帮我把测试跑绿" minLength:"1" maxLength:"9000"`
	Model          string          `json:"model,omitempty" example:"sonnet"`
	Effort         string          `json:"effort,omitempty" example:"high" enums:"low,medium,high,max"`
	LocalSessionID string          `json:"local_session_id,omitempty" example:"3f1c2a9e-7d4b-4e2a-9f00-1a2b3c4d5e6f"`
	SendAuth       *CommandAuthDoc `json:"send_auth,omitempty"`
	InterjectAuth  *CommandAuthDoc `json:"interject_auth,omitempty"`
}

// AgentSayResultDoc 是统一发话 200 回应的 data（票 73）：route 是事后结果
// （封闭词汇只增不改，以 model/say.go 为准）；instruction 只在指令路径
// （inbox/queued）非空，网页路径（web_direct/web_resume）为 null。
type AgentSayResultDoc struct {
	Route       string           `json:"route" example:"web_direct" enums:"web_direct,web_resume,inbox,queued"`
	Instruction *InstructionItem `json:"instruction"`
}

// SessionEventDoc 是事件时间线条目：只含元数据（api.md 第 8 节）。
type SessionEventDoc struct {
	ID         string    `json:"id"`
	Event      string    `json:"event" example:"PermissionRequest"`
	Outcome    string    `json:"outcome" example:"held"`
	HTTPStatus int       `json:"http_status"`
	LatencyMs  int       `json:"latency_ms"`
	RequestID  string    `json:"request_id"`
	CreatedAt  time.Time `json:"created_at"`
}

// SessionEventsPageDoc 是事件时间线的回应壳（分页 meta 见包络）。
type SessionEventsPageDoc struct {
	Items []SessionEventDoc `json:"items"`
}

// —— 首次初始化接口的文档形态（api.md 第 13 节，票 01） ——

// SetupStatusDoc 是 GET /setup/status 的 data：未初始化时带表单默认值；
// 已初始化时只有 initialized=true。
type SetupStatusDoc struct {
	Initialized             bool          `json:"initialized"`
	RegistrationModeDefault string        `json:"registration_mode_default" example:"open" enums:"open,closed"`
	SMTP                    *SetupSMTPDoc `json:"smtp"`
}

// SetupSMTPDoc 是初始化状态里的 SMTP 展示形态：永远没有口令。
type SetupSMTPDoc struct {
	Configured bool   `json:"configured"`
	Host       string `json:"host" example:"smtp.example.com"`
	Port       int    `json:"port" example:"587"`
	Username   string `json:"username" example:"no-reply@example.com"`
	From       string `json:"from" example:"Hermes <no-reply@example.com>"`
	Encryption string `json:"encryption" example:"starttls" enums:"starttls,smtps,none"`
}

// SetupRequestDoc 是 POST /setup 的请求体（api.md 第 13 节）。
type SetupRequestDoc struct {
	Code             string             `json:"code" example:"AB12CD34"`
	Email            string             `json:"email"`
	Password         string             `json:"password"`
	RegistrationMode string             `json:"registration_mode" example:"open" enums:"open,closed"`
	SMTP             *SetupSMTPInputDoc `json:"smtp"`
}

// SetupSMTPInputDoc 是初始化提交里的 SMTP 覆盖：字段都可省略，缺项回退配置。
type SetupSMTPInputDoc struct {
	Host       string `json:"host"`
	Port       int    `json:"port" example:"587"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	From       string `json:"from"`
	Encryption string `json:"encryption" example:"starttls" enums:"starttls,smtps,none"`
}

// SetupResponseDoc 是 POST /setup 成功后的 data：一对令牌与用户，
// 与登录同一发行路径但不带 expires_in（api.md 第 13 节）。
type SetupResponseDoc struct {
	AccessToken  string      `json:"access_token"`
	RefreshToken string      `json:"refresh_token"`
	User         UserPayload `json:"user"`
}

// RequestStatsDoc 是请求统计的回应（api.md 第 7 节 stats 的键与口径）。
type RequestStatsDoc struct {
	Total   int64 `json:"total"`
	Pending int64 `json:"pending"`
	Decided int64 `json:"decided"`
	// ByStatus / ByDecisionType / ByDecisionVia 是封闭词汇到计数的映射。
	ByStatus       map[string]int64 `json:"by_status"`
	ByDecisionType map[string]int64 `json:"by_decision_type"`
	ByDecisionVia  map[string]int64 `json:"by_decision_via"`
	// 等待时长：created → decided_at，未决策不计。
	AvgWaitSeconds    float64 `json:"avg_wait_seconds"`
	MedianWaitSeconds float64 `json:"median_wait_seconds"`
	WaitSamples       int64   `json:"wait_samples"`
	// 超时（expired/denied_timeout）与本地先处理（client_gone）的计数与
	// 占比；分母是 total。
	TimeoutCount      int64                  `json:"timeout_count"`
	TimeoutRate       float64                `json:"timeout_rate"`
	LocalHandledCount int64                  `json:"local_handled_count"`
	LocalHandledRate  float64                `json:"local_handled_rate"`
	RiskCount         int64                  `json:"risk_count"`
	RiskRate          float64                `json:"risk_rate"`
	ByToken           []RequestStatBucketDoc `json:"by_token"`
	ByProject         []RequestStatBucketDoc `json:"by_project"`
	ByTool            []RequestStatBucketDoc `json:"by_tool"`
	// 轮次是 Stop 入口事件数的近似值，恒带近似标注。
	TurnCount       int64 `json:"turn_count"`
	TurnCountApprox bool  `json:"turn_count_approx"`
}

// RequestStatBucketDoc 是统计分布的一个分桶。
type RequestStatBucketDoc struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

// RequestHistoryItemDoc 是历史列表条目：摘要视图加正文可用标注。
type RequestHistoryItemDoc struct {
	RequestSummaryDoc
	ContentAvailable bool `json:"content_available"`
}

// RequestsHistoryListDoc 是历史列表的回应壳。
type RequestsHistoryListDoc struct {
	Items []RequestHistoryItemDoc `json:"items"`
}

// —— 代理通道的消息回应（api.md 第 7.1 节，票 01，ADR-0013） ——

// AgentMessageDoc 是 GET /sessions/{id}/messages 的一条消息：text 已解密。
type AgentMessageDoc struct {
	ID          string    `json:"id"`
	Seq         int64     `json:"seq" example:"1"`
	Role        string    `json:"role" example:"user" enums:"user,assistant,system"`
	ContentType string    `json:"content_type" example:"text" enums:"text,image"`
	Text        string    `json:"text"`
	CreatedAt   time.Time `json:"created_at"`
	// Origin 是消息来源标注（票 33）：空=实时会话流；local_window=本机旧窗
	// 口写入、由代理监视补传的消息（网页据此渲染“本机窗口”徽标）。
	Origin string `json:"origin" example:"local_window" enums:",local_window"`
}

// SessionMessagesResponse 是消息增量读取的回应：按 seq 升序，has_more
// 标记是否还有更多（客户端按最后一个 seq 继续追问）。
type SessionMessagesResponse struct {
	Messages []AgentMessageDoc `json:"messages"`
	HasMore  bool              `json:"has_more"`
}

// SendMessageRequestDoc 是 POST /sessions/{id}/messages 的请求体（票 02，
// spec 3.5）：远程会话单条消息，上限与指令正文一致（9000 字符）。
type SendMessageRequestDoc struct {
	Text string `json:"text" example:"帮我看一下构建日志" minLength:"1" maxLength:"9000"`
	// 票 58：网页签的就是会话行的当前取值；带了但与行不一致 → 409。
	Model  string          `json:"model"`
	Effort string          `json:"effort" enums:"low,medium,high,max"`
	Auth   *CommandAuthDoc `json:"auth"`
}

// CommandAuthDoc 是指令签名信封（票 24）：服务器只验形状，验签在本机代理。
type CommandAuthDoc struct {
	DeviceID string `json:"device_id"`
	TS       int64  `json:"ts"`
	Nonce    string `json:"nonce"`
	Sig      string `json:"sig"`
}

// AgentProxyDoc 是 GET /agent/proxies 的一行（票 05b）：一条有效的
// purpose=agent 接入、当前在线状态、白名单与运行中会话数。
type AgentProxyDoc struct {
	AgentID         string   `json:"agent_id" example:"a1b2c3d4e5f6"`
	Name            string   `json:"name" example:"远程代理"`
	Online          bool     `json:"online"`
	Folders         []string `json:"folders"`
	RunningSessions int64    `json:"running_sessions"`
	// 票 58：可选模型清单、推理强度档位与新对话缺省值（最后上报的快照；
	// 旧代理不上报为 []/空串）。
	Models        []OfferedModelDoc `json:"models"`
	Efforts       []string          `json:"efforts"`
	DefaultModel  string            `json:"default_model"`
	DefaultEffort string            `json:"default_effort"`
}

// OfferedModelDoc 是可选模型清单里的一项（票 58）：id 是 --model 原样值，
// default = 不带参数；label 是展示名。
type OfferedModelDoc struct {
	ID    string `json:"id" example:"sonnet"`
	Label string `json:"label" example:"claude-sonnet-4-6"`
}

// AgentCreateRequestDoc 是 POST /agent/sessions 的请求体（票 05b）。
type AgentCreateRequestDoc struct {
	AgentID string `json:"agent_id" example:"a1b2c3d4e5f6"`
	Folder  string `json:"folder" example:"C:/work/demo"`
	Text    string `json:"text" example:"帮我看一下构建日志" maxLength:"9000"`
	// 票 58：可选模型与推理强度（空 = 代理配置默认）。
	Model  string `json:"model" example:"sonnet"`
	Effort string `json:"effort" example:"high" enums:"low,medium,high,max"`
}

// AgentResumeRequestDoc 是 POST /agent/sessions/resume 的请求体（票 05b；
// 票 19 增补 folder 与 mode）。
type AgentResumeRequestDoc struct {
	AgentID   string `json:"agent_id" example:"a1b2c3d4e5f6"`
	SessionID string `json:"session_id" example:"0f8fad5b-d9cb-469f-a165-70867728950e"`
	Fork      bool   `json:"fork"`
	// Folder 是 transcript 所在目录（票 19）：源行不存在时服务端用它补 cwd。
	Folder string `json:"folder" example:"C:/work/demo"`
	// Mode 是续开模式（票 19 方案 C）：fork（默认）| takeover。
	Mode string `json:"mode" example:"fork"`
	// 票 58：可选模型与推理强度（缺省沿用目标行已有取值或空）。
	Model  string `json:"model" example:"sonnet"`
	Effort string `json:"effort" example:"high" enums:"low,medium,high,max"`
}

// AgentModelSwitchRequestDoc 是 POST /sessions/{id}/model 的请求体（票 58）。
type AgentModelSwitchRequestDoc struct {
	Model  string          `json:"model" example:"sonnet"`
	Effort string          `json:"effort" example:"high" enums:"low,medium,high,max"`
	Auth   *CommandAuthDoc `json:"auth"`
}

// AgentSessionCreatedDoc 是新建/续开的回应：值实际是会话行 ID（前端按它
// 跳转 /sessions/{id}），键名沿用前端契约（票 05b）。
type AgentSessionCreatedDoc struct {
	ClaudeSessionID string `json:"claude_session_id" example:"3f1c2a9e-7d4b-4e2a-9f00-1a2b3c4d5e6f"`
}

// AgentFollowRequestDoc 是 POST /agent/sessions/follow 的请求体（票 65）：
// local_session_id（本机对话行 ID）与 session_key + cwd（电脑条目）二选一。
type AgentFollowRequestDoc struct {
	AgentID        string `json:"agent_id" example:"a1b2c3d4e5f6"`
	LocalSessionID string `json:"local_session_id,omitempty" example:"3f1c2a9e-7d4b-4e2a-9f00-1a2b3c4d5e6f"`
	SessionKey     string `json:"session_key,omitempty" example:"0f8fad5b-d9cb-469f-a165-70867728950e"`
	CWD            string `json:"cwd,omitempty" example:"C:/work/demo"`
}

// AgentFollowResultDoc 是 POST /agent/sessions/follow 的回应（票 65）：
// follow_session_id 是跟随行 ID；online=false 表示行已建、帧未发（代理离线）。
type AgentFollowResultDoc struct {
	FollowSessionID string `json:"follow_session_id" example:"7c9e6679-7425-40de-944b-e07fc1f90ae7"`
	Online          bool   `json:"online" example:"true"`
}

// AgentStopAllDoc 是 POST /agent/sessions/stop-all 的回应（票 23）：stopped
// 是成功送达停止指令的活跃远程会话数。
type AgentStopAllDoc struct {
	Stopped int `json:"stopped" example:"2"`
}

// AgentDirDoc 是 GET /agent/dirs 的一行（票 12）：白名单根下的一条直属
// 子目录，path 是完整路径（前端直接用作新建会话的 folder）。
type AgentDirDoc struct {
	Name string `json:"name" example:"subproj"`
	Path string `json:"path" example:"C:/work/demo/subproj"`
}

// ResumableSessionDoc 是可续开列表的一行（票 05b、ADR-0014）：Folder 是
// 归属子目录（票 13）——子树扫描后每条 transcript 有自己的归属目录；
// ConversationID 是票 68 增的对话规范行 ID（没有为 null）。
type ResumableSessionDoc struct {
	SessionID      string  `json:"session_id" example:"0f8fad5b-d9cb-469f-a165-70867728950e"`
	DisplayName    string  `json:"display_name"`
	Summary        string  `json:"summary"`
	CreatedAt      string  `json:"created_at"`
	Interactive    bool    `json:"interactive"`
	Folder         string  `json:"folder" example:"C:/work/demo/subproj"`
	ConversationID *string `json:"conversation_id"`
}

// DriverViewDoc 是对话的”谁在驱动”块（票 68 §2.7）：state 是
// local_running/local_waiting/web_running/none 之一；agent_online 是该对话
// 所属远程助手当前是否在线；updated_at 恒为非空 RFC3339 字符串（有最近
// 事件时间用它，否则用规范行的 created_at）。
type DriverViewDoc struct {
	State       string `json:"state" enums:"local_running,local_waiting,web_running,none"`
	AgentOnline bool   `json:"agent_online"`
	UpdatedAt   string `json:"updated_at" example:"2026-12-20T00:00:00Z"`
}

// ConversationDoc 是 GET /agent/conversations 的条目（票 68 §2.1）。
type ConversationDoc struct {
	ID              string        `json:"id"`
	SessionKey      string        `json:"session_key"`
	CWD             string        `json:"cwd"`
	ProjectName     string        `json:"project_name"`
	Title           string        `json:"title"`
	DisplayName     string        `json:"display_name"`
	LastPrompt      string        `json:"last_prompt"`
	ShortKey        string        `json:"short_key"`
	SubAgent        bool          `json:"sub_agent"`
	WebSessionID    *string       `json:"web_session_id"`
	LocalSessionID  *string       `json:"local_session_id"`
	ViewOnly        bool          `json:"view_only"`
	State           string        `json:"state" enums:"running,waiting,idle,ended"`
	PendingRequests int64         `json:"pending_requests"`
	Driver          DriverViewDoc `json:"driver"`
	CreatedAt       time.Time     `json:"created_at"`
}

// ConversationPageDoc 是 GET /agent/conversations 的回应壳（分页 meta 见包络）。
type ConversationPageDoc struct {
	Items []ConversationDoc `json:"items"`
}

// ConversationDetailDoc 是 GET /sessions/{id} 的 conversation 块（票 68 §2.3，
// 按主会话补充：没有网页行时 agent_id 按目录覆盖归属反查，仍无助手为 null）。
type ConversationDetailDoc struct {
	ID             string        `json:"id"`
	AgentID        *string       `json:"agent_id"`
	WebSessionID   *string       `json:"web_session_id"`
	LocalSessionID *string       `json:"local_session_id"`
	LastPrompt     string        `json:"last_prompt"`
	RowIDs         []string      `json:"row_ids"`
	Driver         DriverViewDoc `json:"driver"`
}
