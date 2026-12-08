// 会话视图接口（api.md 第 8 节）：列表、详情（含排队指令数）与事件
// 时间线（只含元数据，不含载荷内容）。全部要求登录且属主隔离：
// 会话行的 user_id 条件保证只能看到自己的会话。
package http

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	servicessessions "git.podcode.net/podcode/hermes/services/sessions"
)

// registerClaudeSessionRoutes 挂会话视图接口。
func registerClaudeSessionRoutes(api gin.IRouter, deps Deps) {
	h := &sessionViewHandlers{sessions: deps.Sessions, log: deps.Log}
	g := api.Group("", requestMeta(), requireAuth(deps))
	g.GET("/sessions", h.list)
	g.GET("/sessions/:id", h.detail)
	g.GET("/sessions/:id/events", h.events)
}

type sessionViewHandlers struct {
	sessions *servicessessions.Service
	log      *slog.Logger
}

// list 处理 GET /sessions?state=&page&limit（api.md 第 8 节）。
//
//	@Summary		会话列表
//	@Description	分页返回当前用户的会话（api.md 第 8 节）：状态、来源 Token、项目目录与最近活动，最近活动的在前。state 与 pending_requests（票 06）是读视图层的值：有 pending 请求就是 waiting；ended_at 非空就是 ended；存的是 waiting 但已无 pending 就是 running；其余照存值。校正只影响回应，不改库、不发 session.updated。
//	@Tags			会话
//	@Produce		json
//	@Security		BearerAuth
//	@Param			state	query		string	false	"running、waiting、idle 或 ended"
//	@Param			page	query		int		false	"页码，默认 1"
//	@Param			limit	query		int		false	"每页条数，默认 20，最大 100"
//	@Success		200		{object}	http.SessionsPageDoc
//	@Failure		400		{object}	httpx.Envelope	"validation_failed：state 不合法"
//	@Failure		401		{object}	httpx.Envelope	"unauthorized：请先登录"
//	@Router			/api/v1/sessions [get]
func (h *sessionViewHandlers) list(c *gin.Context) {
	page, limit, ok := pageParams(c)
	if !ok {
		return
	}
	views, total, err := h.sessions.List(c.Request.Context(), userIDOf(c), servicessessions.ListInput{
		State: c.Query("state"),
		Page:  page,
		Limit: limit,
	})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	items := make([]gin.H, 0, len(views))
	for i := range views {
		items = append(items, sessionView(&views[i]))
	}
	httpx.OKWithMeta(c, http.StatusOK, gin.H{"items": items}, httpx.Meta{
		"total": total, "page": page, "limit": limit,
	})
}

// detail 处理 GET /sessions/{id}（api.md 第 8 节）：会话摘要加排队指令数。
//
//	@Summary		会话详情
//	@Description	返回当前用户的一条会话：摘要与排队中的指令数（api.md 第 8 节）。state 与 pending_requests 的读视图校正与列表一致（票 06）。未知或不属于当前用户按 404（api.md 第 2 节）。
//	@Tags			会话
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"会话 ID"
//	@Success		200	{object}	http.SessionDetailDoc
//	@Failure		401	{object}	httpx.Envelope	"unauthorized"
//	@Failure		404	{object}	httpx.Envelope	"not_found：不存在或不属于当前用户"
//	@Router			/api/v1/sessions/{id} [get]
func (h *sessionViewHandlers) detail(c *gin.Context) {
	view, queued, err := h.sessions.Get(c.Request.Context(), userIDOf(c), c.Param("id"))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, sessionDetailView(view, queued))
}

// events 处理 GET /sessions/{id}/events?page&limit：只含元数据。
//
//	@Summary		会话事件时间线
//	@Description	分页返回该会话的入口记录（api.md 第 8 节）：只含元数据——事件名、处理结果、HTTP 状态、延迟与请求 ID，不含载荷内容。
//	@Tags			会话
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string	true	"会话 ID"
//	@Param			page	query		int		false	"页码，默认 1"
//	@Param			limit	query		int		false	"每页条数，默认 20，最大 100"
//	@Success		200		{object}	http.SessionEventsPageDoc
//	@Failure		401		{object}	httpx.Envelope	"unauthorized"
//	@Failure		404		{object}	httpx.Envelope	"not_found：不存在或不属于当前用户"
//	@Router			/api/v1/sessions/{id}/events [get]
func (h *sessionViewHandlers) events(c *gin.Context) {
	page, limit, ok := pageParams(c)
	if !ok {
		return
	}
	items, total, err := h.sessions.Events(c.Request.Context(), userIDOf(c), c.Param("id"), servicessessions.EventsInput{
		Page:  page,
		Limit: limit,
	})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	out := make([]gin.H, 0, len(items))
	for i := range items {
		out = append(out, gin.H{
			"id":          items[i].ID,
			"event":       items[i].Event,
			"outcome":     items[i].Outcome,
			"http_status": items[i].HTTPStatus,
			"latency_ms":  items[i].LatencyMs,
			"request_id":  items[i].RequestID,
			"created_at":  items[i].CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	httpx.OKWithMeta(c, http.StatusOK, gin.H{"items": out}, httpx.Meta{
		"total": total, "page": page, "limit": limit,
	})
}

// sessionView 拼列表条目（api.md 第 8 节）：状态、标题（票 P2-02）、来源
// Token、项目目录与最近活动。title 只在用户自定义了会话标题时非空。
// 短标识三元组（票 02）由 model.SessionRefOf 派生：display_name 标题优先、
// short_key 取标识末 4 位、sub_agent 标记子代理行；属主语义不变——行
// 已经过属主条件，派生是纯函数。state 与 pending_requests（票 06）由
// services/sessions 在读时补齐：state 是校正后的值（有 pending 就是
// waiting、ended_at 非空就是 ended、存值 waiting 且无 pending 就是
// running、其余照存值），pending_requests 只数 status=pending 的请求行，
// 没有就是 0；校正只影响回应，不改库、不发 session.updated。
func sessionView(v *model.ClaudeSessionView) gin.H {
	sess := &v.ClaudeSession
	ref := model.SessionRefOf(*sess)
	return gin.H{
		"id":               sess.ID,
		"state":            sess.State,
		"token_name":       v.TokenName,
		"title":            sess.Title,
		"project_name":     sess.ProjectName,
		"cwd":              sess.CWD,
		"model":            sess.Model,
		"last_event_at":    timeStrOf(sess.LastEventAt),
		"created_at":       sess.CreatedAt.UTC().Format(time.RFC3339),
		"display_name":     ref.DisplayName,
		"short_key":        ref.ShortKey,
		"sub_agent":        ref.SubAgent,
		"pending_requests": v.PendingRequests,
	}
}

// sessionDetailView 拼详情：列表条目加排队指令数与首见/结束时间点。
func sessionDetailView(v *model.ClaudeSessionView, queued int64) gin.H {
	body := sessionView(v)
	body["queued_instructions"] = queued
	body["first_seen_at"] = v.ClaudeSession.FirstSeenAt.UTC().Format(time.RFC3339)
	body["ended_at"] = timeStrOf(v.ClaudeSession.EndedAt)
	return body
}
