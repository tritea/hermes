package model

import "time"

// Request 是一条请求聚合（system-design 1.2 requests）：一条 Hook 事件带来的、
// 需要用户做出决定才能继续的事项。状态机与回应封闭集见 system-design 2.1
// 与 ADR-0004；状态转换只经带条件的状态更新完成（repository/request）。
type Request struct {
	ID              string `gorm:"column:id;primaryKey;size:36"`
	UserID          string `gorm:"column:user_id;size:36;index;not null"`
	ClaudeSessionID string `gorm:"column:claude_session_id;size:36;index;not null"`
	Kind            string `gorm:"column:kind;size:16;not null"`
	Status          string `gorm:"column:status;size:16;not null;default:pending;index"`
	HookEvent       string `gorm:"column:hook_event;size:64;not null"`
	ToolName        string `gorm:"column:tool_name;size:128;not null;default:''"`
	Summary         string `gorm:"column:summary;size:200;not null;default:''"`
	// Content 是完整的工具输入视图（票 15 起按记录加密，当前存明文）：
	// permission 是原始 tool_input，question 是 {questions:[...]}，plan 是 {plan:"…"}。
	Content []byte `gorm:"column:content"`
	// RiskFlags 是命中的高风险写法（system-design 第 4 节），只用于界面提示。
	RiskFlags []string `gorm:"column:risk_flags;serializer:json;type:json"`
	// GraceUntil 是通知可以发出的最早时间（通知延迟，票 13 消费）；
	// WaitUntil 是等待窗口的截止时间（持有调用据此到期）。
	GraceUntil *time.Time `gorm:"column:grace_until"`
	WaitUntil  *time.Time `gorm:"column:wait_until;index"`
	// 决策记录：只有用户（网页或 API）或超时拒绝会填；超时拒绝的 via 是 system。
	DecidedAt       *time.Time `gorm:"column:decided_at"`
	DecisionType    string     `gorm:"column:decision_type;size:16;not null;default:''"`
	DecisionVia     string     `gorm:"column:decision_via;size:16;not null;default:''"`
	DecisionMessage []byte     `gorm:"column:decision_message"`
	Answers         []byte     `gorm:"column:answers"`
	// RespondedAt 与 ResponseStatus 记录回应是否写出：sent 表示已交给
	// Claude Code；client_gone 表示对端已断开、回应没有写出；none 表示
	// 没有调用可以回应（启动时的 abandoned）。
	RespondedAt    *time.Time `gorm:"column:responded_at"`
	ResponseStatus string     `gorm:"column:response_status;size:16;not null;default:''"`
	CreatedAt      time.Time  `gorm:"column:created_at;not null"`
}

// TableName 指定表名：requests（system-design 1.2），不用 GORM 的复数推断。
func (Request) TableName() string { return "requests" }

// 请求状态的封闭词汇（system-design 2.1 的状态机）。
const (
	// RequestStatusPending 等待决策的唯一状态；只有它能接受决策。
	RequestStatusPending = "pending"
	// RequestStatusApproved 同意。
	RequestStatusApproved = "approved"
	// RequestStatusDenied 拒绝，可附言。
	RequestStatusDenied = "denied"
	// RequestStatusDeniedInterrupt 拒绝并停止。
	RequestStatusDeniedInterrupt = "denied_interrupt"
	// RequestStatusAnswered 提问或计划得到答案。
	RequestStatusAnswered = "answered"
	// RequestStatusHandedBack 交回本地。
	RequestStatusHandedBack = "handed_back"
	// RequestStatusExpired 等待窗口结束，没有开启超时拒绝。
	RequestStatusExpired = "expired"
	// RequestStatusDeniedTimeout 等待窗口结束，开启了超时拒绝。
	RequestStatusDeniedTimeout = "denied_timeout"
	// RequestStatusClientGone 等待期间对端取消或已在本地处理。
	RequestStatusClientGone = "client_gone"
	// RequestStatusAbandoned 服务重启或用户被停用而不再等待的请求。
	RequestStatusAbandoned = "abandoned"
)

// 请求类型的封闭词汇（api.md 第 7 节）：权限确认、提问、计划审批。
const (
	RequestKindPermission = "permission"
	RequestKindQuestion   = "question"
	RequestKindPlan       = "plan"
)

// responseStatus 的封闭词汇（system-design 1.2）：回应是否写出。
const (
	// ResponseStatusSent 回应已交给 Claude Code（是否被采用服务端无法确认）。
	ResponseStatusSent = "sent"
	// ResponseStatusClientGone 对端已断开，回应没有写出。
	ResponseStatusClientGone = "client_gone"
	// ResponseStatusNone 没有调用可以回应（abandoned）。
	ResponseStatusNone = "none"
)

// 决策类型的封闭词汇（api.md 第 7 节决策请求体的 type 字段）。
// denied_interrupt 不单独占一个 type：deny 带 interrupt:true 表达。
const (
	DecisionTypeAllow    = "allow"
	DecisionTypeDeny     = "deny"
	DecisionTypeHandback = "handback"
	DecisionTypeAnswer   = "answer"
)

// 决策来源的封闭词汇：网页、API 客户端，或系统（超时拒绝）。
const (
	DecisionViaWeb    = "web"
	DecisionViaAPI    = "api"
	DecisionViaSystem = "system"
)

// IsRequestTerminal 报告状态是否终态。pending 之外都是终态，终态不可再变
// （system-design 2.1）；repository 的转换全部带 status='pending' 条件。
func IsRequestTerminal(status string) bool {
	return status != RequestStatusPending
}

// DecisionTargetStatus 把一条合法决策映射到终态。interrupt 只跟 deny 组合
// （api.md 第 7 节）；其余类型不认识时返回错误——封闭词汇之外的决策
// 编不出状态（ADR-0004）。计划审批的同意按 system-design 2.1 记
// answered（“提问或计划得到答案”），回应因此带原始正文（api.md 第 4 节
// “计划被同意”的形态）。
func DecisionTargetStatus(kind, decisionType string, interrupt bool) (string, error) {
	switch decisionType {
	case DecisionTypeAllow:
		if kind == RequestKindPlan {
			return RequestStatusAnswered, nil
		}
		return RequestStatusApproved, nil
	case DecisionTypeDeny:
		if interrupt {
			return RequestStatusDeniedInterrupt, nil
		}
		return RequestStatusDenied, nil
	case DecisionTypeHandback:
		if interrupt {
			return "", errDecisionTarget("handback 不接受 interrupt")
		}
		return RequestStatusHandedBack, nil
	case DecisionTypeAnswer:
		if interrupt {
			return "", errDecisionTarget("answer 不接受 interrupt")
		}
		return RequestStatusAnswered, nil
	default:
		return "", errDecisionTarget("决策类型 " + decisionType + " 不在封闭集合里")
	}
}

// TimeoutTargetStatus 等待窗口结束时的去向：开启超时拒绝回拒绝并带预设附言
// （denied_timeout），否则不带回决定（expired）。
func TimeoutTargetStatus(denyOnTimeout bool) string {
	if denyOnTimeout {
		return RequestStatusDeniedTimeout
	}
	return RequestStatusExpired
}

// errDecisionTarget 构造状态映射错误。
type errDecisionTarget string

func (e errDecisionTarget) Error() string { return string(e) }

// RequestPatch 是一次状态转换携带的字段变更。只有非零值字段会被写库；
// repository 用带条件的 UPDATE 应用它，影响行数为 0 表示状态已被别人改走。
type RequestPatch struct {
	Status          string
	DecidedAt       *time.Time
	DecisionType    string
	DecisionVia     string
	DecisionMessage []byte
	Answers         []byte
	RespondedAt     *time.Time
	ResponseStatus  string
}

// RequestView 是列表与详情接口的视图载荷：请求行加上会话与上报 Token
// 的摘要字段（api.md 第 7 节）。由 repository 拼装，transports 渲染。
type RequestView struct {
	Request Request

	SessionID       string // 会话行 ID
	ProjectName     string // 会话的项目名
	SessionCWD      string // 会话的工作目录
	SessionState    string // 会话状态（running/waiting/idle/ended）
	SessionTitle    string // 会话标题（票 02：用户在 Claude Code 里改过才有）
	SessionShortKey string // 会话短标识（票 02：标识末 4 位，子代理行取 agent_id）
	SessionSubAgent bool   // 是否子代理行（票 02：agent_id 非空即独立会话行）
	TokenName       string // 上报 Token 的名称
	// TokenPurpose 是上报 Token 的用途（票 28）：agent=远程代理会话，
	// hooks=本机上报。网页据此只在远程会话的权限请求上显示“本对话内
	// 不再询问”；服务器也用它校验 remember_tool 的来源。
	TokenPurpose string
	// AgentChallenge 是代理随 permission.request 发来的签名挑战（票 24，
	// 方向 2，可选）：网页用本地保存的代理公钥验签，失败即禁用批准。
	AgentChallenge *RequestAgentChallenge
	// AgentRisk / AgentRiskReasons 是代理在本机判定的风险分级与原因
	// （票 27）：green/yellow/red；只随 pending 请求的内存挑战存在。
	AgentRisk        string
	AgentRiskReasons []string
}

// RequestAgentChallenge 是 permission.request 的代理签名挑战（票 24）：
// 由 services/requests 在内存里暂存，读视图带出给网页验签。
type RequestAgentChallenge struct {
	ProxyFP     string   `json:"proxy_fp"`
	Risk        string   `json:"risk"`
	RiskReasons []string `json:"risk_reasons,omitempty"`
	ToolUseID   string   `json:"tool_use_id"`
	Nonce       string   `json:"nonce"`
	ExpiresAt   int64    `json:"expires_at"`
	ProxySig    string   `json:"proxy_sig"`
}
