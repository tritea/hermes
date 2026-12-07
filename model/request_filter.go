package model

import "time"

// RequestFilter 是请求历史列表与导出的筛选条件（P2-01，api.md 第 7 节）。
// 零值字段一律表示“不按该维度筛”；From/To 是 created_at 的闭区间。
// 全部条件都叠加在仓储方法的属主条件（user_id）之上。
type RequestFilter struct {
	// Status 的封闭词汇：pending（默认，收件箱）、done（全部终态）、all。
	Status string
	// Kind 的封闭词汇：permission | question | plan。
	Kind string
	// ToolName 按工具名精确匹配。
	ToolName string
	// TokenID 是上报 API Token 的 ID：requests 表不存它，经会话行关联
	// （system-design 1.2）。
	TokenID string
	// SessionID 是会话行 ID（requests.claude_session_id）。
	SessionID string
	// DecisionVia 的封闭词汇：web | api | system。
	DecisionVia string
	// From/To 是 created_at 的闭区间端点（RFC3339，传输层解析）。
	From *time.Time
	To   *time.Time
	// RiskOnly 为 true 时只取 risk_flags 非空的行（命中高风险写法）。
	RiskOnly bool
	// Q 是 summary 的子串匹配（明文 ≤200 字；正文加密，不做全文检索）。
	Q string
}

// 请求历史 status 参数的封闭词汇（api.md 第 7 节）。
const (
	RequestHistoryStatusPending = "pending"
	RequestHistoryStatusDone    = "done"
	RequestHistoryStatusAll     = "all"
)

// ValidRequestHistoryStatus 报告 status 是否在封闭词汇里。
func ValidRequestHistoryStatus(s string) bool {
	switch s {
	case RequestHistoryStatusPending, RequestHistoryStatusDone, RequestHistoryStatusAll:
		return true
	}
	return false
}

// ValidRequestKind 报告 kind 是否是封闭词汇里的请求类型。
func ValidRequestKind(kind string) bool {
	switch kind {
	case RequestKindPermission, RequestKindQuestion, RequestKindPlan:
		return true
	}
	return false
}

// ValidDecisionVia 报告决策来源是否在封闭词汇里。
func ValidDecisionVia(via string) bool {
	switch via {
	case DecisionViaWeb, DecisionViaAPI, DecisionViaSystem:
		return true
	}
	return false
}

// RequestHistoryRow 是历史列表、导出与统计共用的投影行：requests 的
// 元数据列加上会话项目、状态与上报 Token 摘要。加密列不在其中——历史
// 视图只有元数据与明文摘要（超保留期后正文明文置空，元数据长期可查）。
type RequestHistoryRow struct {
	ID        string
	CreatedAt time.Time
	Kind      string
	Status    string
	ToolName  string
	Summary   string
	RiskFlags []string
	// ContentAvailable 报告行还带着未过期的正文：正文超保留期被置空后
	// 为 false，页面据此如实标注“正文已过期清除”（P2-01 验收第 6 条）。
	ContentAvailable bool
	DecidedAt        *time.Time
	DecisionType     string
	DecisionVia      string
	ResponseStatus   string
	SessionID        string
	ProjectName      string
	SessionState     string
	SessionCWD       string
	// 会话短标识三元组（票 02）：repository 从投影行的 title/session_key/
	// agent_id 派生，transports 直接渲染——列表与详情、事件载荷同形。
	SessionTitle    string
	SessionShortKey string
	SessionSubAgent bool
	TokenID         string
	TokenName       string
	WaitUntil       *time.Time
}

// RequestStatBucket 是统计分布的一个分桶：键加计数。
type RequestStatBucket struct {
	Key   string
	Count int64
}

// RequestStats 是统计接口的载荷（api.md 第 7 节 GET /requests/stats）。
// 全部比率分母都是 Total；Total 为 0 时比率一律 0。
type RequestStats struct {
	From time.Time
	To   time.Time

	Total   int64
	Pending int64
	// Decided 是 decided_at 非空的行数：等待时长的样本口径。
	Decided int64

	ByStatus       map[string]int64
	ByDecisionType map[string]int64
	ByDecisionVia  map[string]int64

	// 等待时长 = created_at → decided_at（未决策不计，超保留期删除的行不计）。
	AvgWaitSeconds    float64
	MedianWaitSeconds float64
	WaitSamples       int64

	// 超时：expired 或 denied_timeout（等待窗口结束，没有等到用户决定）。
	TimeoutCount int64
	TimeoutRate  float64

	// 本地先处理：client_gone——同会话的下一个入口事件到达，等待被
	// 本机 Claude Code 的推进取代（system-design 2.1）。
	LocalHandledCount int64
	LocalHandledRate  float64

	// 高风险写法：risk_flags 非空。
	RiskCount int64
	RiskRate  float64

	ByToken   []RequestStatBucket
	ByProject []RequestStatBucket
	ByTool    []RequestStatBucket

	// TurnCount 是轮次的近似计数：时间范围内的 Stop 入口事件数（一轮
	// 工作结束对应一次 Stop）。近似口径：一条 Stop 不保证恰好一轮
	// （压缩继续、异常中断都会偏离），且入口记录超保留期整行删除。
	// TurnCountApprox 恒为 true，提醒客户端如实标注。
	TurnCount       int64
	TurnCountApprox bool
}
