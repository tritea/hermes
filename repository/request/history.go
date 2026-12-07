// history.go：请求历史的读路径（P2-01，api.md 第 7 节的筛选列表、
// 统计行与导出行）。一条带 JOIN 的投影查询同时服务三个出口：元数据列
// 加会话项目与上报 Token 摘要，加密列不取——历史视图只有元数据与明文
// 摘要。会话与 Token 用 LEFT JOIN：会话行超保留期被删除后，请求的
// 元数据仍可查，对应摘要列只是为空。
package request

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// historySelect 是投影列清单。risk_flags 以原始 JSON 文本取出（裸
// Select 不走 GORM 的列序列化器），读后再解析；两个 JOIN 表都只取
// 摘要列。别名的蛇形命名与投影结构体的字段一一对应。短标识三元组的
// 原料（title/session_key/agent_id）也在这里取出，toModelRow 里用
// model 的纯函数派生（票 02）。
const historySelect = "requests.id, requests.created_at, requests.kind, requests.status, " +
	"requests.tool_name, requests.summary, requests.risk_flags AS risk_flags_raw, " +
	"LENGTH(requests.content) AS content_len, " +
	"requests.decided_at, requests.decision_type, requests.decision_via, " +
	"requests.response_status, requests.wait_until, requests.claude_session_id AS session_id, " +
	"claude_sessions.project_name AS project_name, claude_sessions.state AS session_state, " +
	"claude_sessions.cwd AS session_cwd, " +
	"claude_sessions.title AS session_title, " +
	"claude_sessions.session_key AS session_key, claude_sessions.agent_id AS session_agent_id, " +
	"claude_sessions.api_token_id AS token_id, api_tokens.name AS token_name"

// historyJoins 是两条 LEFT JOIN：会话行或 Token 行被保留期清理后，
// 请求行仍然出现在历史里，对应摘要列为空（NULL → 零值）。
const historyJoins = "LEFT JOIN claude_sessions ON claude_sessions.id = requests.claude_session_id " +
	"LEFT JOIN api_tokens ON api_tokens.id = claude_sessions.api_token_id"

// historyRiskNotEmptySQL 判定 risk_flags 非空：序列化后的空数组是 '[]'，
// nil 切片按 json null 或 SQL NULL 落库。CAST 成文本比较在 SQLite 与
// PostgreSQL（json → text）上行为一致，不用任何方言函数。
const historyRiskNotEmptySQL = "CAST(requests.risk_flags AS TEXT) NOT IN ('[]', 'null', '')"

// historyRow 是 SQL 投影行：RiskFlagsRaw 持有原始 JSON 文本，转模型行时
// 解析（PG 的 json 列与 SQLite 的文本列都能扫进 []byte）。会话短标识的
// 原料（title/session_key/agent_id）在这里是原始列，toModelRow 派生。
type historyRow struct {
	ID             string
	CreatedAt      time.Time
	Kind           string
	Status         string
	ToolName       string
	Summary        string
	RiskFlagsRaw   []byte
	ContentLen     int64
	DecidedAt      *time.Time
	DecisionType   string
	DecisionVia    string
	ResponseStatus string
	SessionID      string
	ProjectName    string
	SessionState   string
	SessionCWD     string
	SessionTitle   string
	SessionKey     string
	SessionAgentID string
	TokenID        string
	TokenName      string
	WaitUntil      *time.Time
}

// toModelRow 把投影行转成模型行：解析 risk_flags 的 JSON 文本，并按
// model 的纯函数派生会话短标识三元组（票 02）。解析失败按错误返回
// （fail closed）：不把坏数据悄悄当空标记放行。
func toModelRow(r historyRow) (model.RequestHistoryRow, error) {
	flags := []string{}
	if len(r.RiskFlagsRaw) > 0 {
		if err := json.Unmarshal(r.RiskFlagsRaw, &flags); err != nil {
			return model.RequestHistoryRow{}, fmt.Errorf("failed to decode risk_flags of request %s: %w", r.ID, err)
		}
	}
	return model.RequestHistoryRow{
		ID:               r.ID,
		CreatedAt:        r.CreatedAt,
		Kind:             r.Kind,
		Status:           r.Status,
		ToolName:         r.ToolName,
		Summary:          r.Summary,
		RiskFlags:        flags,
		ContentAvailable: r.ContentLen > 0,
		DecidedAt:        r.DecidedAt,
		DecisionType:     r.DecisionType,
		DecisionVia:      r.DecisionVia,
		ResponseStatus:   r.ResponseStatus,
		SessionID:        r.SessionID,
		ProjectName:      r.ProjectName,
		SessionState:     r.SessionState,
		SessionCWD:       r.SessionCWD,
		SessionTitle:     r.SessionTitle,
		SessionShortKey:  model.SessionShortKeyOf(r.SessionKey, r.SessionAgentID),
		SessionSubAgent:  strings.TrimSpace(r.SessionAgentID) != "",
		TokenID:          r.TokenID,
		TokenName:        r.TokenName,
		WaitUntil:        r.WaitUntil,
	}, nil
}

// toModelRows 把投影行批量转成模型行，遇到第一条解析失败即返回错误。
func toModelRows(rows []historyRow) ([]model.RequestHistoryRow, error) {
	out := make([]model.RequestHistoryRow, 0, len(rows))
	for i := range rows {
		row, err := toModelRow(rows[i])
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

// historyConditions 组装属主条件与全部筛选条件（不带投影列与排序）。
// Status 的空串按 pending 处理（收件箱的历史语义）；all 表示不筛状态。
// 计数与取行各自从这份条件出发，互不共享语句状态。
func historyConditions(db *gorm.DB, userID string, f model.RequestFilter) *gorm.DB {
	q := db.Table("requests").
		Joins(historyJoins).
		Where("requests.user_id = ?", userID)
	switch f.Status {
	case model.RequestHistoryStatusAll:
		// 不筛状态：pending 与全部终态都在内。
	case model.RequestHistoryStatusDone:
		q = q.Where("requests.status <> ?", model.RequestStatusPending)
	case "", model.RequestHistoryStatusPending: // pending 与 StatusPending 同词
		q = q.Where("requests.status = ?", model.RequestStatusPending)
	default:
		// 传输层已按封闭词汇校验；走到这里说明调用方编了不在集合里的值，
		// 按字面匹配比静默放宽更稳（通常一条都匹配不到）。
		q = q.Where("requests.status = ?", f.Status)
	}
	if f.Kind != "" {
		q = q.Where("requests.kind = ?", f.Kind)
	}
	if f.ToolName != "" {
		q = q.Where("requests.tool_name = ?", f.ToolName)
	}
	if f.SessionID != "" {
		q = q.Where("requests.claude_session_id = ?", f.SessionID)
	}
	if f.TokenID != "" {
		q = q.Where("claude_sessions.api_token_id = ?", f.TokenID)
	}
	if f.DecisionVia != "" {
		q = q.Where("requests.decision_via = ?", f.DecisionVia)
	}
	if f.From != nil {
		q = q.Where("requests.created_at >= ?", *f.From)
	}
	if f.To != nil {
		q = q.Where("requests.created_at <= ?", *f.To)
	}
	if f.RiskOnly {
		q = q.Where(historyRiskNotEmptySQL)
	}
	if f.Q != "" {
		// LOWER 两侧统一大小写口径：SQLite 与 PostgreSQL 的 LIKE 对
		// ASCII 大小写的行为因此一致。q 是字面子串（likePattern 转义
		// 通配符），不是模式。
		q = q.Where("LOWER(requests.summary) LIKE LOWER(?) ESCAPE '\\'", likePattern(f.Q))
	}
	return q
}

// likePattern 把子串转成 LIKE 模式：转义 LIKE 通配符与转义符本身。
func likePattern(q string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + replacer.Replace(q) + "%"
}

// ListRequestHistory 分页取属主的请求历史（api.md 第 7 节扩展筛选参数）。
// 返回投影行与匹配总数；total 不受分页影响。
func (s *Store) ListRequestHistory(ctx context.Context, userID string, f model.RequestFilter, page, limit int) ([]model.RequestHistoryRow, int64, error) {
	var total int64
	if err := historyConditions(dbtx.From(ctx, s.db), userID, f).Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("failed to count request history: %w", err)
	}
	var rows []historyRow
	offset := (page - 1) * limit
	err := historyConditions(dbtx.From(ctx, s.db), userID, f).
		Select(historySelect).
		Order("requests.created_at DESC, requests.id DESC").
		Offset(offset).Limit(limit).
		Scan(&rows).Error
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list request history: %w", err)
	}
	out, err := toModelRows(rows)
	if err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// ListHistoryRows 不分页取属主的匹配行（统计与导出的行源）。limit > 0
// 时作为行数上限（导出的防失控护栏），<= 0 表示不限。旧到新排序：
// 导出的 CSV 按时间正序读。
func (s *Store) ListHistoryRows(ctx context.Context, userID string, f model.RequestFilter, limit int) ([]model.RequestHistoryRow, error) {
	q := historyConditions(dbtx.From(ctx, s.db), userID, f).
		Select(historySelect).
		Order("requests.created_at ASC, requests.id ASC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	var rows []historyRow
	if err := q.Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed to list request history rows: %w", err)
	}
	return toModelRows(rows)
}
