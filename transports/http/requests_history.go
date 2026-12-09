// requests_history.go：请求历史的传输层（P2-01）——筛选参数解析、统计
// 接口、CSV 导出接口。列表接口在 requests.go，与本文件共用筛选解析。
package http

import (
	"encoding/csv"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	servicesrequests "git.podcode.net/podcode/hermes/services/requests"
)

// requestsMaxQLen 是 q 的长度上限：summary 本身 <=200 字，超长搜索词
// 必然匹配不到。搜索词超限按 400 validation_failed 拒绝，不静默截断。
const requestsMaxQLen = 200

// exportMaxRows 是导出的行数护栏：同筛选条件下最多导出这么多行（防止
// 一次失控的查询拖垮服务；正常用户 7 天的量远低于此）。
const exportMaxRows = 10000

// parseRequestFilter 解析 GET /requests 与 /requests/export.csv 共用的
// 筛选参数（api.md 第 7 节）。status 缺省 pending（收件箱语义）；
// from/to 是 RFC3339 闭区间端点；非法值一律 400 validation_failed。
func parseRequestFilter(c *gin.Context) (model.RequestFilter, bool) {
	var f model.RequestFilter
	if s := c.Query("status"); s != "" {
		if !model.ValidRequestHistoryStatus(s) {
			httpx.Error(c, 400, model.CodeValidationFailed, "status 只能是 pending、done 或 all")
			return f, false
		}
		f.Status = s
	} else {
		f.Status = model.RequestHistoryStatusPending
	}
	if k := c.Query("kind"); k != "" {
		if !model.ValidRequestKind(k) {
			httpx.Error(c, 400, model.CodeValidationFailed, "kind 只能是 permission、question 或 plan")
			return f, false
		}
		f.Kind = k
	}
	if t := c.Query("tool_name"); t != "" {
		f.ToolName = t
	}
	if s := c.Query("session_id"); s != "" {
		f.SessionID = s
	}
	if t := c.Query("token_id"); t != "" {
		f.TokenID = t
	}
	if v := c.Query("decision_via"); v != "" {
		if !model.ValidDecisionVia(v) {
			httpx.Error(c, 400, model.CodeValidationFailed, "decision_via 只能是 web、api 或 system")
			return f, false
		}
		f.DecisionVia = v
	}
	riskRaw := c.Query("risk")
	if riskRaw != "" {
		risk, err := strconv.ParseBool(riskRaw)
		if err != nil {
			httpx.Error(c, 400, model.CodeValidationFailed, "risk 必须是布尔值")
			return f, false
		}
		if risk {
			f.RiskOnly = true
		}
	}
	qRaw := c.Query("q")
	if qRaw != "" {
		if utf8.RuneCountInString(qRaw) > requestsMaxQLen {
			httpx.Error(c, 400, model.CodeValidationFailed, "q 最多 200 字符")
			return f, false
		}
		f.Q = qRaw
	}
	from, to, ok := parseHistoryRange(c)
	if !ok {
		return f, false
	}
	f.From = from
	f.To = to
	return f, true
}

// parseHistoryRange 解析 from/to（RFC3339，闭区间端点）。缺省皆无；
// 解析失败按 400 validation_failed 拒绝。
func parseHistoryRange(c *gin.Context) (*time.Time, *time.Time, bool) {
	var from, to *time.Time
	if raw := c.Query("from"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			httpx.Error(c, 400, model.CodeValidationFailed, "from 必须是 RFC3339 时间")
			return nil, nil, false
		}
		from = &t
	}
	if raw := c.Query("to"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			httpx.Error(c, 400, model.CodeValidationFailed, "to 必须是 RFC3339 时间")
			return nil, nil, false
		}
		to = &t
	}
	return from, to, true
}

// historyItemView 拼历史列表条目：键与收件箱的摘要视图一致，另加
// content_available——正文超保留期被置空的行如实标注（P2-01）。
// session 块与 requestSummaryView、services/requests/events.go 的
// requestEventPayloadOf 同形（票 02）：键集合与取值三处一致，短标识
// 三元组由 repository 的投影派生，这里只渲染。
func historyItemView(row *model.RequestHistoryRow, now time.Time) gin.H {
	return gin.H{
		"id":         row.ID,
		"kind":       row.Kind,
		"status":     row.Status,
		"tool_name":  row.ToolName,
		"summary":    row.Summary,
		"created_at": row.CreatedAt.UTC().Format(time.RFC3339),
		"session": gin.H{
			"id":           row.SessionID,
			"project_name": row.ProjectName,
			"cwd":          row.SessionCWD,
			"state":        row.SessionState,
			"title":        row.SessionTitle,
			"short_key":    row.SessionShortKey,
			"sub_agent":    row.SessionSubAgent,
		},
		"token":             gin.H{"id": row.TokenID, "name": row.TokenName},
		"wait_until":        timeStrOf(row.WaitUntil),
		"seconds_left":      secondsLeftOf(row.WaitUntil, now),
		"content_available": row.ContentAvailable,
	}
}

// stats 处理 GET /requests/stats?from=&to=（P2-01，api.md 第 7 节）。
//
// @Summary     请求统计
// @Description 当前用户时间范围内的请求统计：总数、pending/已决策数、按状态/
// @Description 决策类型/决策来源的构成、平均与中位等待时长（created→decided_at，
// @Description 未决策不计）、超时率（expired/denied_timeout 占比）、本地先处理率
// @Description （client_gone 占比）、高风险占比、按接入/项目/工具的分布；
// @Description turn_count 是时间范围内 Stop 入口事件数的近似轮次
// @Description （turn_count_approx 恒为 true：一轮结束对应一次 Stop，
// @Description 但压缩继续、异常中断会偏离；入口记录超保留期整行删除，不计入）。
// @Description from/to 缺省近 7 天；from 不早于 to 回 400。
// @Tags        请求与决策
// @Produce     json
// @Security    BearerAuth
// @Param       from query    string               false "范围起点（RFC3339），缺省 now-7d"
// @Param       to   query    string               false "范围终点（RFC3339），缺省 now"
// @Success     200  {object} http.RequestStatsDoc "{total, pending, decided, by_status, ...}"
// @Failure     400  {object} httpx.Envelope       "validation_failed：时间范围不合法"
// @Failure     401  {object} httpx.Envelope       "unauthorized"
// @Router      /api/v1/requests/stats [get]
func (h *requestHandlers) stats(c *gin.Context) {
	toRaw, fromRaw := c.Query("to"), c.Query("from")
	now := h.now()
	to := now
	if toRaw != "" {
		t, err := time.Parse(time.RFC3339, toRaw)
		if err != nil {
			httpx.Error(c, 400, model.CodeValidationFailed, "to 必须是 RFC3339 时间")
			return
		}
		to = t
	}
	// 缺省范围：近 7 天（口径常量在服务层，避免两处各写一个 7）。
	from := to.Add(-servicesrequests.StatsDefaultDays * 24 * time.Hour)
	if fromRaw != "" {
		t, err := time.Parse(time.RFC3339, fromRaw)
		if err != nil {
			httpx.Error(c, 400, model.CodeValidationFailed, "from 必须是 RFC3339 时间")
			return
		}
		from = t
	}
	res, err := h.requests.RequestStats(c.Request.Context(), userIDOf(c), from, to)
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OKWithMeta(c, 200, statsView(res), httpx.Meta{
		"from": res.From.UTC().Format(time.RFC3339),
		"to":   res.To.UTC().Format(time.RFC3339),
	})
}

// statsView 把统计聚合转成 JSON 载荷：比率保持浮点；分布是有序数组。
func statsView(s *model.RequestStats) gin.H {
	return gin.H{
		"total":               s.Total,
		"pending":             s.Pending,
		"decided":             s.Decided,
		"by_status":           s.ByStatus,
		"by_decision_type":    s.ByDecisionType,
		"by_decision_via":     s.ByDecisionVia,
		"avg_wait_seconds":    s.AvgWaitSeconds,
		"median_wait_seconds": s.MedianWaitSeconds,
		"wait_samples":        s.WaitSamples,
		"timeout_count":       s.TimeoutCount,
		"timeout_rate":        s.TimeoutRate,
		"local_handled_count": s.LocalHandledCount,
		"local_handled_rate":  s.LocalHandledRate,
		"risk_count":          s.RiskCount,
		"risk_rate":           s.RiskRate,
		"by_token":            bucketsView(s.ByToken),
		"by_project":          bucketsView(s.ByProject),
		"by_tool":             bucketsView(s.ByTool),
		"turn_count":          s.TurnCount,
		"turn_count_approx":   s.TurnCountApprox,
	}
}

// bucketsView 把分桶转成 [{key,count}] 数组。
func bucketsView(buckets []model.RequestStatBucket) []gin.H {
	out := make([]gin.H, 0, len(buckets))
	for _, b := range buckets {
		out = append(out, gin.H{"key": b.Key, "count": b.Count})
	}
	return out
}

// exportCSV 处理 GET /requests/export.csv（P2-01，api.md 第 7 节）。
//
// @Summary     导出请求历史 CSV
// @Description 与列表接口同一套筛选参数（同解析、同默认值），把匹配的
// @Description 请求元数据导出为 CSV：id、created_at、kind、tool_name、summary、
// @Description status、decision_type、decision_via、risk_flags、token_name、
// @Description project、wait_seconds。不含加密正文。防公式注入：以
// @Description = + - @ 开头的单元格加前导单引号。UTF-8 带 BOM，Excel 直接打开
// @Description 中文不乱码。最多导出 10000 行（护栏），不翻页。
// @Tags        请求与决策
// @Produce     text/csv
// @Security    BearerAuth
// @Param       status       query    string         false "pending | done | all，默认 pending"
// @Param       kind         query    string         false "permission | question | plan"
// @Param       tool_name    query    string         false "工具名精确匹配"
// @Param       token_id     query    string         false "上报 API Token 的 ID"
// @Param       session_id   query    string         false "会话行 ID"
// @Param       from         query    string         false "created_at 下界（RFC3339，含）"
// @Param       to           query    string         false "created_at 上界（RFC3339，含）"
// @Param       risk         query    bool           false "true 时只取 risk_flags 非空的行"
// @Param       decision_via query    string         false "web | api | system"
// @Param       q            query    string         false "summary 子串（≤200 字）"
// @Success     200          {string} string         "CSV 文本（attachment 下载）"
// @Failure     400          {object} httpx.Envelope "validation_failed：筛选参数不合法"
// @Failure     401          {object} httpx.Envelope "unauthorized"
// @Router      /api/v1/requests/export.csv [get]
func (h *requestHandlers) exportCSV(c *gin.Context) {
	filter, ok := parseRequestFilter(c)
	if !ok {
		return
	}
	rows, err := h.requests.RequestHistoryRows(c.Request.Context(), userIDOf(c), filter, exportMaxRows)
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	name := "requests-" + h.now().UTC().Format("20060102") + ".csv"
	c.Header("Content-Disposition", `attachment; filename="`+name+`"`)
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Status(200)
	writeRequestsCSV(c.Writer, rows)
}

// csvHeader 是导出列（api.md 第 7 节：元数据 + 摘要，不含加密正文）。
var csvHeader = []string{
	"id", "created_at", "kind", "tool_name", "summary", "status",
	"decision_type", "decision_via", "risk_flags", "token_name", "project", "wait_seconds",
}

// writeRequestsCSV 把历史行写成 CSV：先写 UTF-8 BOM（Excel 识别中文），
// 再写表头与数据行；wait_seconds 只对已决策的行给 created→decided_at
// 的秒数，未决策留空。
func writeRequestsCSV(w io.Writer, rows []model.RequestHistoryRow) {
	// UTF-8 BOM：Excel 靠它识别编码。
	if _, err := w.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return
	}
	cw := csv.NewWriter(w)
	cw.UseCRLF = true // Excel 友好的行结尾（RFC4180）
	_ = cw.Write(csvHeader)
	for i := range rows {
		row := &rows[i]
		flags := row.RiskFlags
		if flags == nil {
			flags = []string{}
		}
		_ = cw.Write([]string{
			csvSafe(row.ID),
			csvSafe(row.CreatedAt.UTC().Format(time.RFC3339)),
			csvSafe(row.Kind),
			csvSafe(row.ToolName),
			csvSafe(row.Summary),
			csvSafe(row.Status),
			csvSafe(row.DecisionType),
			csvSafe(row.DecisionVia),
			csvSafe(strings.Join(flags, ";")),
			csvSafe(row.TokenName),
			csvSafe(row.ProjectName),
			waitSecondsCell(row),
		})
	}
	cw.Flush()
}

// waitSecondsCell 等待秒数单元格：已决策给整数秒，未决策留空。
func waitSecondsCell(row *model.RequestHistoryRow) string {
	if row.DecidedAt == nil {
		return ""
	}
	return strconv.FormatInt(int64(row.DecidedAt.Sub(row.CreatedAt).Seconds()), 10)
}

// csvSafe 防公式注入：以 = + - @ 开头的单元格加前导单引号（OWASP CSV
// 注入建议），让 Excel/Sheets 把它当文本而不是公式执行。
func csvSafe(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@':
		return "'" + s
	}
	return s
}
