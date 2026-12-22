// agent_conversations.go 是对话列表接口（票 68 §2.1）：GET
// /api/v1/agent/conversations。登录门槛与 GET /sessions 列表一致（不要
// 邮箱安全验证）。只读，不发起代理扫描；电脑上只在扫描结果里的条目由前端
// 用 GET /agent/resumable 按 conversation_id 回填。
package http

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	"git.podcode.net/podcode/hermes/services"
	servicessessions "git.podcode.net/podcode/hermes/services/sessions"
)

// listConversations 处理 GET /agent/conversations?agent_id=&folder=&subtree=&open=&page=&limit=
// （票 68 §2.1）：返回该远程助手名下的对话（网页行与本机行按会话键归并），
// 按 driver.updated_at 倒序、并列按 id。
//
// @Summary     对话列表
// @Description 分页返回当前用户某远程助手名下的对话（票 68 §2.1）：网页行（含只读跟随行）与该助手的本机行按会话键归并成一条，子代理行独立成条；按 updated_at 倒序（并列按 id）。folder 可选（精确匹配，大小写/分隔符归一）；subtree=1 改为目录子树匹配；open=1 只要网页行未结束且状态为 running/waiting/idle 的对话。driver.state 是 local_running/local_waiting/web_running/none 之一。本接口不发起代理扫描。
// @Tags        代理
// @Produce     json
// @Security    BearerAuth
// @Param       agent_id query    string true  "代理的 public_id"
// @Param       folder   query    string false "目录（精确匹配，默认非子树）"
// @Param       subtree  query    string false "1 表示目录子树匹配，默认 0"
// @Param       open     query    string false "1 只取打开着的对话"
// @Param       page     query    int    false "页码，默认 1"
// @Param       limit    query    int    false "每页条数，默认 50，最大 100"
// @Success     200      {object} http.ConversationPageDoc
// @Failure     400      {object} httpx.Envelope "validation_failed：agent_id 缺失或分页参数非法"
// @Failure     401      {object} httpx.Envelope "unauthorized"
// @Failure     404      {object} httpx.Envelope "not_found：代理不存在或不属于当前用户"
// @Router      /api/v1/agent/conversations [get]
func (h *sessionViewHandlers) listConversations(c *gin.Context) {
	agentID := c.Query("agent_id")
	if agentID == "" {
		writeServiceError(c, h.log, services.ValidationError([]model.FieldIssue{{Field: "agent_id", Rule: "required"}}))
		return
	}
	page := 1
	if raw := c.Query("page"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			writeServiceError(c, h.log, services.ValidationError([]model.FieldIssue{{Field: "page", Rule: "positive_integer"}}))
			return
		}
		page = parsed
	}
	limit := servicessessions.ConversationsDefaultLimit
	if raw := c.Query("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			writeServiceError(c, h.log, services.ValidationError([]model.FieldIssue{{Field: "limit", Rule: "positive_integer"}}))
			return
		}
		limit = parsed
		if limit > servicessessions.ConversationsMaxLimit {
			limit = servicessessions.ConversationsMaxLimit
		}
	}
	subtree := queryFlag(c.Query("subtree"))
	open := queryFlag(c.Query("open"))
	views, total, err := h.sessions.ListConversations(c.Request.Context(), userIDOf(c), agentID,
		servicessessions.ListConversationsInput{
			Folder:  c.Query("folder"),
			Subtree: subtree,
			Open:    open,
			Page:    page,
			Limit:   limit,
		})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	items := make([]gin.H, 0, len(views))
	for i := range views {
		items = append(items, conversationListItemJSON(views[i]))
	}
	// 契约 §2.1 的回应形态是 {items,total,page,limit}：数据体里带齐四个字段
	// （前端接口层按 data 解析），同时照既有分页约定在 meta 里重复总数与
	// 分页参数（GET /sessions 等列表的消费方照旧可用）。
	httpx.OKWithMeta(c, http.StatusOK, gin.H{
		"items": items, "total": total, "page": page, "limit": limit,
	}, httpx.Meta{
		"total": total, "page": page, "limit": limit,
	})
}

// queryFlag 解析布尔查询参数：1/true 为真（大小写不敏感），其余为假。
func queryFlag(raw string) bool {
	raw = strings.ToLower(strings.TrimSpace(raw))
	return raw == "1" || raw == "true"
}

// conversationDriverJSON 映射 driver 块（列表与详情共用）：state、
// agent_online 与 updated_at（RFC3339）。updated_at 三者都没有时间时退回
// 规范行的 created_at（契约字段是非空 RFC3339 字符串，前端 schema 也不收
// null）。
func conversationDriverJSON(d model.DriverView, createdAt time.Time) gin.H {
	return gin.H{
		"state":        d.State,
		"agent_online": d.AgentOnline,
		"updated_at":   updatedAtStr(d.UpdatedAt, createdAt),
	}
}

// updatedAtStr 输出 driver.updated_at 的 RFC3339 文本：有最近事件时间用它，
// 否则用规范行创建时间。
func updatedAtStr(updatedAt *time.Time, createdAt time.Time) string {
	if updatedAt != nil {
		return updatedAt.UTC().Format(time.RFC3339)
	}
	return createdAt.UTC().Format(time.RFC3339)
}

// nullableID 把空串映射成 null、非空映射成字符串（web_session_id /
// local_session_id / agent_id 的 string|null 契约）。
func nullableID(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// conversationListItemJSON 拼 GET /agent/conversations 的条目（票 68 §2.1；
// 票 72 起带 last_prompt）。
func conversationListItemJSON(c model.ConversationView) gin.H {
	return gin.H{
		"id":               c.ID,
		"session_key":      c.SessionKey,
		"cwd":              c.CWD,
		"project_name":     c.ProjectName,
		"title":            c.Title,
		"display_name":     c.DisplayName,
		"last_prompt":      c.LastPrompt,
		"short_key":        c.ShortKey,
		"sub_agent":        c.SubAgent,
		"web_session_id":   nullableID(c.WebSessionID),
		"local_session_id": nullableID(c.LocalSessionID),
		"view_only":        c.ViewOnly,
		"state":            c.State,
		"pending_requests": c.PendingRequests,
		"driver":           conversationDriverJSON(c.Driver, c.CreatedAt),
		"created_at":       c.CreatedAt.UTC().Format(time.RFC3339),
	}
}

// conversationDetailJSON 拼 GET /sessions/{id} 的 conversation 块（票 68
// §2.3，加主会话补充：没有网页行时 agent_id 按目录覆盖归属反查，仍无助手
// 覆盖才是 null）：id、agent_id、web_session_id、local_session_id、
// last_prompt、row_ids、driver。
func conversationDetailJSON(c *model.ConversationView) gin.H {
	if c == nil {
		return nil
	}
	rowIDs := c.RowIDs
	if rowIDs == nil {
		rowIDs = []string{}
	}
	return gin.H{
		"id":               c.ID,
		"agent_id":         nullableID(c.AgentID),
		"web_session_id":   nullableID(c.WebSessionID),
		"local_session_id": nullableID(c.LocalSessionID),
		"last_prompt":      c.LastPrompt,
		"row_ids":          rowIDs,
		"driver":           conversationDriverJSON(c.Driver, c.CreatedAt),
	}
}
