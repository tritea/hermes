// 通知接口（api.md 第 7 节）：提醒列表与已读标记。全部要求登录；hermes_
// 凭证在 requireAuth 就被 403 拒绝（api.md 第 3 节）；非属主的提醒一律
// 404（api.md 第 1 节）。
package http

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/httpx"
)

// registerNoticeRoutes 挂通知接口：requireAuth 通过后处理器从上下文取属主。
func registerNoticeRoutes(api gin.IRouter, deps Deps) {
	h := &noticeHandlers{notices: deps.Notices, log: deps.Log}
	g := api.Group("/notices", requestMeta(), requireAuth(deps), requireStepUpGate(deps))
	g.GET("", h.list)
	g.GET("/:id", h.detail)
	g.POST("/:id/read", h.markRead)
	g.POST("/:id/end", h.endHold)
}

// noticesService 是通知接口的能力，由 services/notices.Service 实现。
// List/Get 返回带会话块的读视图（票 03）；MarkRead 返回裸提醒行——已读
// 标记不重拼会话块。
type noticesService interface {
	List(ctx context.Context, userID string, page, limit int) ([]model.NoticeView, int64, error)
	Get(ctx context.Context, userID, noticeID string) (*model.NoticeView, error)
	MarkRead(ctx context.Context, userID, noticeID string) (*model.Notice, error)
	EndHold(ctx context.Context, userID, noticeID string) error
}

type noticeHandlers struct {
	notices noticesService
	log     *slog.Logger
}

// list 处理 GET /notices?page&limit（api.md 第 7 节）：新的在前，正文
// （已解密）随条目返回。
//
// @Summary     提醒列表
// @Description 分页返回当前用户的提醒，新的在前：id、kind、title、body、session、read_at、hold_ended_at、created_at。body 是 Claude 的最后一条回复（最多 4000 字符，到期清理后为空串）；hold_ended_at 非空表示值守挂起已因超时结束（ADR-0007）。session 是会话摘要块（票 03）：{id, display_name, short_key, sub_agent, exists}，display_name 标题优先、short_key 取标识末 4 位，会话行被到期清理后只带 id（exists=false），session_id 保留。
// @Tags        通知
// @Produce     json
// @Security    BearerAuth
// @Param       page  query    int false "页码，默认 1"
// @Param       limit query    int false "每页条数，默认 20，最大 100"
// @Success     200   {object} http.NoticesListDoc
// @Failure     401   {object} httpx.Envelope "unauthorized"
// @Failure     403   {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Router      /api/v1/notices [get]
func (h *noticeHandlers) list(c *gin.Context) {
	userID := userIDOf(c)
	page, limit, ok := pageParams(c)
	if !ok {
		return
	}
	rows, total, err := h.notices.List(c.Request.Context(), userID, page, limit)
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for i := range rows {
		items = append(items, noticeItemView(&rows[i]))
	}
	httpx.OKWithMeta(c, 200, gin.H{"items": items}, httpx.Meta{
		"total": total, "page": page, "limit": limit,
	})
}

// markRead 处理 POST /notices/{id}/read（api.md 第 7 节）：204，幂等——
// 已经读过的再标一次仍 204；未知或非属主 404。
//
// @Summary     标记已读
// @Description 标记属主的一条提醒已读，204。幂等：已读过的再标一次仍 204。目标不存在或不属于当前用户按 404（api.md 第 1 节）。
// @Tags        通知
// @Security    BearerAuth
// @Param       id  path     string true "提醒 ID"
// @Success     204 {object} httpx.Envelope
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     403 {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Failure     404 {object} httpx.Envelope "not_found：提醒不存在，或不属于当前用户"
// @Router      /api/v1/notices/{id}/read [post]
func (h *noticeHandlers) markRead(c *gin.Context) {
	_, err := h.notices.MarkRead(c.Request.Context(), userIDOf(c), c.Param("id"))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// detail 处理 GET /notices/{id}（票 01，api.md 第 7 节）：单条提醒详情，
// 条目与列表同形（正文已解密）。未知或不属于当前用户一律 404（api.md
// 第 1 节），不泄露是否存在。
//
// @Summary     提醒详情
// @Description 返回属主的一条提醒，条目与列表同形：id、kind、title、body、session_id、read_at、hold_ended_at、created_at，另带 session 会话摘要块（票 03，与列表条目同形）。body 是解密后的正文。目标不存在或不属于当前用户按 404（api.md 第 1 节）。
// @Tags        通知
// @Produce     json
// @Security    BearerAuth
// @Param       id  path     string true "提醒 ID"
// @Success     200 {object} httpx.Envelope{data=http.NoticeItemDoc}
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     403 {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Failure     404 {object} httpx.Envelope "not_found：提醒不存在，或不属于当前用户"
// @Router      /api/v1/notices/{id} [get]
func (h *noticeHandlers) detail(c *gin.Context) {
	row, err := h.notices.Get(c.Request.Context(), userIDOf(c), c.Param("id"))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, noticeItemView(row))
}

// endHold 处理 POST /notices/{id}/end（ADR-0011）：结束一次值守挂起，
// 204。只对一轮工作结束的提醒有效：挂起中的 Stop 会立即回空回应，
// Claude 结束本轮。目标不存在或不属于当前用户 404；其他类型的提醒 409。
//
// @Summary     结束值守等待
// @Description 结束一次值守挂起（Stop 等待），让 Claude Code 的那一轮立即结束，204。只对一轮工作结束的提醒有效，其他类型的提醒返回 409 conflict；目标不存在或不属于当前用户按 404。幂等：等待已结束时再调用仍 204。
// @Tags        通知
// @Security    BearerAuth
// @Param       id  path     string true "提醒 ID"
// @Success     204 {object} httpx.Envelope
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     403 {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Failure     404 {object} httpx.Envelope "not_found：提醒不存在，或不属于当前用户"
// @Failure     409 {object} httpx.Envelope "conflict：不是一轮工作结束的提醒"
// @Router      /api/v1/notices/{id}/end [post]
func (h *noticeHandlers) endHold(c *gin.Context) {
	if err := h.notices.EndHold(c.Request.Context(), userIDOf(c), c.Param("id")); err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// noticeItemView 拼列表条目（api.md 第 7 节“提醒列表”）：body 是解密后的
// 正文，没有正文（到期清理置空）时是空串。session 块（票 03）与服务层
// 的富化同源：services/notices.List/Get 批量取会话行后放进 NoticeView，
// 这里只渲染；与 notice.created 事件载荷的 session 块（model 的
// NoticeSummary.Session）同形，键集合与取值一致。
func noticeItemView(n *model.NoticeView) gin.H {
	sess := n.Session
	return gin.H{
		"id":            n.Notice.ID,
		"kind":          n.Notice.Kind,
		"title":         n.Notice.Title,
		"body":          noticeBodyOf(&n.Notice),
		"read_at":       timeStrOf(n.Notice.ReadAt),
		"hold_ended_at": timeStrOf(n.Notice.HoldEndedAt),
		"created_at":    n.Notice.CreatedAt.UTC().Format(time.RFC3339),
		"session_id":    n.Notice.ClaudeSessionID,
		"session": gin.H{
			"id":           sess.ID,
			"display_name": sess.DisplayName,
			"short_key":    sess.ShortKey,
			"sub_agent":    sess.SubAgent,
			"exists":       sess.Exists,
		},
	}
}

// noticeBodyOf 取解密后的正文：没有正文（NULL 或零长度密文，codec 的空值
// 语义）时是空串。
func noticeBodyOf(n *model.Notice) string {
	if len(n.Body) == 0 {
		return ""
	}
	return string(n.Body)
}
