// 请求与决策接口（api.md 第 7 节）：列表、详情、提交决策。
package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	servicesauth "git.podcode.net/podcode/hermes/services/auth"
	"git.podcode.net/podcode/hermes/services/requests"
)

// requestsDefaultPage / requestsDefaultLimit 是列表的默认分页。
const (
	requestsDefaultPage  = 1
	requestsDefaultLimit = 20
	requestsMaxLimit     = 100
)

// registerRequestRoutes 挂请求与决策接口，全部要登录（api.md 第 3 节）。
func registerRequestRoutes(r gin.IRouter, deps Deps) {
	h := &requestHandlers{requests: deps.Requests, auth: deps.Auth, clock: deps.Clock, log: deps.Log}
	// r 已是 /api/v1 组（router.go），这里只挂 /requests 前缀。
	// stats 与 export.csv 是 /requests 下的静态段，与 /:id 参数段共存。
	g := r.Group("/requests", requestMeta(), requireAuth(deps), requireStepUpGate(deps))
	g.GET("", h.list)
	g.GET("/stats", h.stats)
	g.GET("/export.csv", h.exportCSV)
	g.GET("/:id", h.detail)
	g.POST("/:id/decision", h.decide)
}

// requestsService 是请求接口的能力，由 services/requests.Service 实现。
type requestsService interface {
	ApplyDecision(ctx context.Context, userID, requestID string, in model.DecisionInput, via string) (*model.Request, error)
	GetRequestView(ctx context.Context, userID, requestID string) (*model.RequestView, error)
	ListRequestHistory(ctx context.Context, userID string, f model.RequestFilter, page, limit int) ([]model.RequestHistoryRow, int64, error)
	RequestStats(ctx context.Context, userID string, from, to time.Time) (*model.RequestStats, error)
	RequestHistoryRows(ctx context.Context, userID string, f model.RequestFilter, limit int) ([]model.RequestHistoryRow, error)
}

type requestHandlers struct {
	requests requestsService
	auth     *servicesauth.Service
	clock    clock.Clock // 列表与详情的 seconds_left 用
	log      *slog.Logger
}

// list 处理 GET /requests（api.md 第 7 节，P2-01 扩展筛选参数）。
//
// @Summary     请求列表
// @Description 分页返回当前用户的请求，支持历史筛选：status（pending/done/all，
// @Description done=全部终态）、kind、tool_name、token_id、session_id、
// @Description from/to（RFC3339 闭区间）、risk（仅高风险）、decision_via（web/api/system）、
// @Description q（summary 子串，明文 ≤200 字，不做正文全文检索）。
// @Description 正文超保留期被置空的行带 content_available=false。
// @Tags        请求与决策
// @Produce     json
// @Security    BearerAuth
// @Param       status       query    string false "pending | done | all，默认 pending"
// @Param       kind         query    string false "permission | question | plan"
// @Param       tool_name    query    string false "工具名精确匹配"
// @Param       token_id     query    string false "上报 API Token 的 ID"
// @Param       session_id   query    string false "会话行 ID"
// @Param       from         query    string false "created_at 下界（RFC3339，含）"
// @Param       to           query    string false "created_at 上界（RFC3339，含）"
// @Param       risk         query    bool   false "true 时只取 risk_flags 非空的行"
// @Param       decision_via query    string false "web | api | system"
// @Param       q            query    string false "summary 子串（≤200 字）"
// @Param       page         query    int    false "页码，默认 1"
// @Param       limit        query    int    false "每页条数，默认 20，最大 100"
// @Success     200          {object} http.RequestsHistoryListDoc
// @Failure     400          {object} httpx.Envelope "validation_failed：筛选参数不合法"
// @Failure     401          {object} httpx.Envelope "unauthorized"
// @Failure     403          {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Router      /api/v1/requests [get]
func (h *requestHandlers) list(c *gin.Context) {
	userID := userIDOf(c)
	filter, ok := parseRequestFilter(c)
	if !ok {
		return
	}
	page, limit, ok := pageParams(c)
	if !ok {
		return
	}
	rows, total, err := h.requests.ListRequestHistory(c.Request.Context(), userID, filter, page, limit)
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for i := range rows {
		items = append(items, historyItemView(&rows[i], h.now()))
	}
	httpx.OKWithMeta(c, 200, gin.H{"items": items}, httpx.Meta{
		"total": total, "page": page, "limit": limit,
	})
}

// detail 处理 GET /requests/{id}（api.md 第 7 节的详情形态）。
//
// @Summary     请求详情
// @Description 返回当前用户的一条请求详情：正文、风险标记、决策记录、会话与来源 Token。
// @Tags        请求与决策
// @Produce     json
// @Security    BearerAuth
// @Param       id  path     string true "请求 ID"
// @Success     200 {object} http.RequestDetailDoc
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     403 {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Failure     404 {object} httpx.Envelope "not_found：不存在或不属于当前用户"
// @Router      /api/v1/requests/{id} [get]
func (h *requestHandlers) detail(c *gin.Context) {
	view, err := h.requests.GetRequestView(c.Request.Context(), userIDOf(c), c.Param("id"))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, 200, requestDetailView(view, h.now()))
}

// decide 处理 POST /requests/{id}/decision（api.md 第 7 节）。
//
// @Summary     提交决策
// @Description 对当前用户的一条 pending 请求提交决策；已结束时 409 request_not_pending。
// @Description 决策体按请求类型区分：permission 收 allow/deny/handback，question 收
// @Description answer/deny/handback，plan 收 allow/deny/handback；附言最多 2000 字符；
// @Description answers 的键必须是问题原文、值必须是选项标签（多选逗号连接）。
// @Tags        请求与决策
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       id   path     string                 true "请求 ID"
// @Param       body body     http.DecisionBodyDoc   true "决策体"
// @Success     200  {object} http.DecisionResultDoc "{status, response_status}"
// @Failure     400  {object} httpx.Envelope         "validation_failed：决策体不合法"
// @Failure     404  {object} httpx.Envelope         "not_found：不存在或不属于当前用户"
// @Failure     409  {object} httpx.Envelope         "request_not_pending：请求已经结束"
// @Router      /api/v1/requests/{id}/decision [post]
func (h *requestHandlers) decide(c *gin.Context) {
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		httpx.Error(c, 400, model.CodeValidationFailed, "请求体无法读取")
		return
	}
	in, err := model.DecodeDecisionInput(raw)
	if err != nil {
		httpx.Error(c, 400, model.CodeValidationFailed, "请求体无法解析为合法 JSON")
		return
	}
	// 拒绝与交回永远免拦截（止损通道）；批准权限与回答提问会让本机 AI
	// 继续执行内容，属于高危操作（票 26）。
	if decisionRequiresStepUp(in) && !requireStepUp(c, h.auth, h.log) {
		return
	}
	req, err := h.requests.ApplyDecision(c.Request.Context(), userIDOf(c), c.Param("id"), in, decisionViaOf(c))
	if err != nil {
		if errors.Is(err, requests.ErrRequestNotPending) {
			httpx.Error(c, 409, model.CodeRequestNotPending, "请求已经结束，不再接受决策")
			return
		}
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, 200, gin.H{"status": req.Status, "response_status": req.ResponseStatus})
}

// decisionRequiresStepUp 报告一次决策是否需要先通过邮箱安全验证：
// allow（权限批准与计划批准）和 answer（回答提问后 AI 会继续执行）需要；
// deny 与 handback 是止损/交回本地的通道，永远放行。
func decisionRequiresStepUp(in model.DecisionInput) bool {
	return in.Type == model.DecisionTypeAllow || in.Type == model.DecisionTypeAnswer
}

// decisionViaOf 记录决策来源。网页与 API 客户端共用同一个接口、用同一种
// 凭证，契约里没有渠道信号——v1 一律记 web；如果票 12（长轮询）的
// 客户端契约后来给出区分方式，从这里换成真实的判定。
func decisionViaOf(*gin.Context) string {
	return model.DecisionViaWeb
}

// pageParams 解析 page/limit 查询参数：缺省 1/20，上限 100；非法值回
// 400 并返回 false。
func pageParams(c *gin.Context) (int, int, bool) {
	page := parseIntDefault(c.Query("page"), requestsDefaultPage)
	limit := parseIntDefault(c.Query("limit"), requestsDefaultLimit)
	if page < 1 || limit < 1 || limit > requestsMaxLimit {
		httpx.Error(c, 400, model.CodeValidationFailed, "page 与 limit 必须是正整数，limit 最大 100")
		return 0, 0, false
	}
	return page, limit, true
}

// parseIntDefault 解析整数查询参数，缺省或非法时返回默认值。
func parseIntDefault(raw string, def int) int {
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	return n
}

// now 取传输层的时钟：详情与列表的 seconds_left 用它。
func (h *requestHandlers) now() time.Time {
	if h.clock == nil {
		return time.Now().UTC()
	}
	return h.clock.Now()
}

// requestSummaryView 拼列表条目（api.md 第 7 节“请求列表”）。
// session 块与 services/requests/events.go 的 requestEventPayloadOf 两处
// 各拼一份、必须保持同形（票 02：REST 列表、详情与 request.created 的
// 键集合与取值一致；事件侧有对应注释互相指向）。短标识三元组由仓储按
// model.SessionRefOf / SessionShortKeyOf 派生后放在视图里，这里只渲染。
func requestSummaryView(v *model.RequestView, now time.Time) gin.H {
	req := &v.Request
	item := gin.H{
		"id":         req.ID,
		"kind":       req.Kind,
		"status":     req.Status,
		"tool_name":  req.ToolName,
		"summary":    req.Summary,
		"created_at": req.CreatedAt.UTC().Format(time.RFC3339),
		"session": gin.H{
			"id":           v.SessionID,
			"project_name": v.ProjectName,
			"cwd":          v.SessionCWD,
			"state":        v.SessionState,
			"title":        v.SessionTitle,
			"short_key":    v.SessionShortKey,
			"sub_agent":    v.SessionSubAgent,
		},
		"token": gin.H{
			"id": v.Request.UserID, "name": v.TokenName,
			// 票 28：agent=远程助手会话；网页据此决定是否显示“本对话内
			// 不再询问”（本机 hook 会话与提问/计划审批不显示）。
			"purpose": v.TokenPurpose,
		},
		"wait_until":   timeStrOf(req.WaitUntil),
		"seconds_left": secondsLeftOf(req.WaitUntil, now),
	}
	// 票 24：代理挑战随请求带出（网页验签失败即禁用批准）。
	if v.AgentChallenge != nil {
		item["agent_challenge"] = v.AgentChallenge
	}
	// 票 27：代理本机风险分级随视图带出（红色显示醒目警示）。只在代理
	// 给出判定时出现；旧数据/非代理请求没有该键。
	if v.AgentRisk != "" {
		item["agent_risk"] = v.AgentRisk
	}
	if len(v.AgentRiskReasons) > 0 {
		item["agent_risk_reasons"] = append([]string(nil), v.AgentRiskReasons...)
	}
	return item
}

// requestDetailView 拼详情视图（api.md 第 7 节详情形态）：
// content、risk_flags、decision 只在详情里给出。
func requestDetailView(v *model.RequestView, now time.Time) gin.H {
	req := &v.Request
	body := requestSummaryView(v, now)
	body["risk_flags"] = riskFlagsOf(req.RiskFlags)
	body["content"] = contentOf(req.Kind, req.Content)
	body["decision"] = decisionView(req)
	body["response_status"] = req.ResponseStatus
	return body
}

// decisionView 拼 decision 对象：结束后给类型、附言或答案，以及来源
// （web | api | system）；没有决策时是 null。
func decisionView(req *model.Request) any {
	if req.DecisionType == "" {
		return nil
	}
	d := gin.H{"type": req.DecisionType, "via": req.DecisionVia}
	if len(req.DecisionMessage) > 0 {
		d["message"] = string(req.DecisionMessage)
	}
	if len(req.Answers) > 0 {
		var answers map[string]any
		if json.Unmarshal(req.Answers, &answers) == nil && answers != nil {
			d["answers"] = answers
		}
	}
	return d
}

// secondsLeftOf 计算等待窗口剩余秒数：pending 且 wait_until 未过才给正值，
// 其余 0。
func secondsLeftOf(waitUntil *time.Time, now time.Time) int {
	if waitUntil == nil {
		return 0
	}
	left := int(waitUntil.Sub(now) / time.Second)
	if left < 0 {
		return 0
	}
	return left
}

// timeStrOf 时间指针转 RFC3339 字符串，可空。
func timeStrOf(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

// riskFlagsOf 保证 risk_flags 永远是数组（空也输出 []）。
func riskFlagsOf(flags []string) []string {
	if flags == nil {
		return []string{}
	}
	return flags
}

// contentOf 拼正文视图：字节列按原样作为 JSON 输出。
func contentOf(kind string, content []byte) any {
	if len(content) == 0 {
		return nil
	}
	var raw json.RawMessage
	if json.Unmarshal(content, &raw) != nil {
		return nil
	}
	return &raw
}
