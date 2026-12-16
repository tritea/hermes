// 管理员接口（api.md 第 11 节）：用户列表、启停、额度、注册开关、
// 审计（只有元数据）与汇总统计。admin 角色必需：普通用户 403
// forbidden，未登录 401 unauthorized。
package http

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	servicesadmin "git.podcode.net/podcode/hermes/services/admin"
)

// registerAdminRoutes 挂管理员接口：requireAuth 通过后 requireAdmin
// 再校验角色，处理器从上下文取操作者。
func registerAdminRoutes(api gin.IRouter, deps Deps) {
	h := &adminHandlers{admin: deps.Admin, log: deps.Log}
	g := api.Group("/admin", requestMeta(), requireAuth(deps), requireStepUpGate(deps), requireAdmin())
	g.GET("/users", h.listUsers)
	g.PATCH("/users/:id", h.setUserStatus)
	g.POST("/users/:id/reset-email", h.resetEmail)
	g.PATCH("/users/:id/quota", h.patchQuota)
	g.GET("/settings", h.getSettings)
	g.PATCH("/settings", h.setSettings)
	g.GET("/audit", h.listAudit)
	g.GET("/stats", h.stats)
}

// requireAdmin 校验上下文里的用户角色：requireAuth 已把用户写进上下文。
// 非管理员 403 forbidden（api.md 第 11 节）。
func requireAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		user := ctxUserOf(c)
		if user == nil || user.Role != model.UserRoleAdmin {
			httpx.Error(c, http.StatusForbidden, model.CodeForbidden, "需要管理员角色")
			c.Abort()
			return
		}
		c.Next()
	}
}

// ctxUserOf 取上下文里的用户；中间件缺失时返回 nil，处理器不该走到这条路。
func ctxUserOf(c *gin.Context) *model.User {
	if v, ok := c.Get(ctxUser); ok {
		if u, ok := v.(*model.User); ok {
			return u
		}
	}
	return nil
}

type adminHandlers struct {
	admin *servicesadmin.Service
	log   *slog.Logger
}

type adminSetStatusReq struct {
	Status string `json:"status" binding:"required"`
}

// setUserStatus 处理 PATCH /admin/users/{id}。
//
// @Summary     启停用户
// @Description 在 active 与 disabled 之间切换（api.md 第 11 节）。不能停用自己，也不能停用最后一个 active 管理员，409 conflict。
// @Description 停用即该用户全部登录下线、全部 API Token 吊销、挂起的调用立即回空回应（请求转 abandoned）。
// @Tags        管理员
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       id   path     string                 true "用户 ID"
// @Param       body body     http.AdminSetStatusDoc true "目标状态"
// @Success     200  {object} http.AdminUserDoc      "更新后的用户"
// @Failure     400  {object} httpx.Envelope         "validation_failed：status 不合法"
// @Failure     401  {object} httpx.Envelope         "unauthorized"
// @Failure     403  {object} httpx.Envelope         "forbidden：需要管理员角色"
// @Failure     404  {object} httpx.Envelope         "not_found：用户不存在"
// @Failure     409  {object} httpx.Envelope         "conflict：不能停用自己或最后一个 active 管理员"
// @Router      /api/v1/admin/users/{id} [patch]
func (h *adminHandlers) setUserStatus(c *gin.Context) {
	var req adminSetStatusReq
	if !bindJSON(c, &req) {
		return
	}
	view, err := h.admin.SetUserStatus(c.Request.Context(), userIDOf(c), c.Param("id"),
		servicesadmin.SetStatusInput{Status: req.Status, Via: "http"})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, adminUserView(view))
}

// resetEmail 处理 POST /admin/users/{id}/reset-email。
//
// @Summary     触发重置邮件
// @Description 给该用户本人发一封重置口令的邮件（api.md 第 11 节、ADR-0005：管理员不经手令牌）。202，回应恒定。
// @Tags        管理员
// @Produce     json
// @Security    BearerAuth
// @Param       id  path     string true "用户 ID"
// @Success     202 {object} httpx.Envelope
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     403 {object} httpx.Envelope "forbidden：需要管理员角色"
// @Failure     404 {object} httpx.Envelope "not_found：用户不存在"
// @Router      /api/v1/admin/users/{id}/reset-email [post]
func (h *adminHandlers) resetEmail(c *gin.Context) {
	err := h.admin.SendResetEmail(c.Request.Context(), userIDOf(c), c.Param("id"))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusAccepted, gin.H{})
}

type adminQuotaReq struct {
	MaxTokens json.RawMessage `json:"max_tokens"`
	MaxHolds  json.RawMessage `json:"max_holds"`
}

// patchQuota 处理 PATCH /admin/users/{id}/quota。
//
// @Summary     调整额度
// @Description 调整该用户的额度覆盖（api.md 第 11 节）：max_tokens 0-20、max_holds 0-30；键缺席不动，显式 null 跟全局默认。调整即时生效。
// @Tags        管理员
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       id   path     string             true "用户 ID"
// @Param       body body     http.AdminQuotaDoc true "额度"
// @Success     200  {object} http.AdminUserDoc  "更新后的用户（含 max_tokens/max_holds）"
// @Failure     400  {object} httpx.Envelope     "validation_failed：数值超范围"
// @Failure     401  {object} httpx.Envelope     "unauthorized"
// @Failure     403  {object} httpx.Envelope     "forbidden：需要管理员角色"
// @Failure     404  {object} httpx.Envelope     "not_found：用户不存在"
// @Router      /api/v1/admin/users/{id}/quota [patch]
func (h *adminHandlers) patchQuota(c *gin.Context) {
	var req adminQuotaReq
	if !bindJSON(c, &req) {
		return
	}
	in := servicesadmin.PatchQuotaInput{}
	tokens, err := quotaValueOf(req.MaxTokens)
	if err != nil {
		httpx.ErrorWithDetails(c, http.StatusBadRequest, model.CodeValidationFailed, "请求参数不合法",
			[]httpx.FieldError{{Field: "max_tokens", Rule: "integer"}})
		return
	}
	in.MaxTokens = tokens
	holds, err := quotaValueOf(req.MaxHolds)
	if err != nil {
		httpx.ErrorWithDetails(c, http.StatusBadRequest, model.CodeValidationFailed, "请求参数不合法",
			[]httpx.FieldError{{Field: "max_holds", Rule: "integer"}})
		return
	}
	in.MaxHolds = holds
	view, err := h.admin.PatchQuota(c.Request.Context(), userIDOf(c), c.Param("id"), in)
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, adminUserView(view))
}

// quotaValueOf 把原始 JSON 值收敛成三态：缺席（空字节）返回 nil 不动；
// 显式 null 是清空覆盖（跟全局默认）；数值落值。
func quotaValueOf(raw json.RawMessage) (*servicesadmin.QuotaValue, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if string(raw) == "null" {
		return &servicesadmin.QuotaValue{Clear: true}, nil
	}
	var n int
	if err := json.Unmarshal(raw, &n); err != nil {
		return nil, err
	}
	return &servicesadmin.QuotaValue{Set: true, Value: n}, nil
}

// listUsers 处理 GET /admin/users?q=&status=&page&limit。
//
// @Summary     管理员用户列表
// @Description 分页返回全部用户（api.md 第 11 节）：id、email、role、status、created_at、last_login_at。
// @Tags        管理员
// @Produce     json
// @Security    BearerAuth
// @Param       q      query    string false "按邮箱子串搜索"
// @Param       status query    string false "pending、active 或 disabled"
// @Param       page   query    int    false "页码，默认 1"
// @Param       limit  query    int    false "每页条数，默认 20，最大 100"
// @Success     200    {object} http.AdminUsersPageDoc
// @Failure     400    {object} httpx.Envelope "validation_failed：status 不合法"
// @Failure     401    {object} httpx.Envelope "unauthorized"
// @Failure     403    {object} httpx.Envelope "forbidden：需要管理员角色"
// @Router      /api/v1/admin/users [get]
func (h *adminHandlers) listUsers(c *gin.Context) {
	page, limit, ok := pageParams(c)
	if !ok {
		return
	}
	items, total, err := h.admin.ListUsers(c.Request.Context(), servicesadmin.ListUsersInput{
		Q:      c.Query("q"),
		Status: c.Query("status"),
		Page:   page,
		Limit:  limit,
	})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OKWithMeta(c, http.StatusOK, gin.H{"items": adminUserItems(items)}, httpx.Meta{
		"total": total, "page": page, "limit": limit,
	})
}

// adminUserItems 拼 api.md 第 11 节的用户条目列表。
func adminUserItems(items []model.AdminUserView) []gin.H {
	out := make([]gin.H, 0, len(items))
	for i := range items {
		out = append(out, adminUserView(&items[i]))
	}
	return out
}

// adminUserView 拼一个用户条目：永远不含口令散列与额度以外的东西。
func adminUserView(v *model.AdminUserView) gin.H {
	return gin.H{
		"id":            v.ID,
		"email":         v.Email,
		"role":          v.Role,
		"status":        v.Status,
		"created_at":    v.CreatedAt.UTC().Format(time.RFC3339),
		"last_login_at": timeStrOf(v.LastLoginAt),
		"max_tokens":    v.QuotaMaxTokens,
		"max_holds":     v.QuotaMaxHolds,
	}
}

// getSettings 处理 GET /admin/settings。
//
// @Summary     系统设置
// @Description 返回系统设置（api.md 第 11 节）：v1 只有注册开关。
// @Tags        管理员
// @Produce     json
// @Security    BearerAuth
// @Success     200 {object} http.AdminSettingsDoc
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     403 {object} httpx.Envelope "forbidden：需要管理员角色"
// @Router      /api/v1/admin/settings [get]
func (h *adminHandlers) getSettings(c *gin.Context) {
	view, err := h.admin.GetSettings(c.Request.Context())
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"registration_mode": view.RegistrationMode})
}

type adminSettingsReq struct {
	RegistrationMode string `json:"registration_mode" binding:"required"`
}

// setSettings 处理 PATCH /admin/settings。
//
// @Summary     更新系统设置
// @Description 更新注册开关（api.md 第 11 节）：open 或 closed，invite 为以后版本保留不可设（400 validation_failed）。切换立即生效。
// @Tags        管理员
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       body body     http.AdminSettingsDoc true "设置"
// @Success     200  {object} http.AdminSettingsDoc "更新后的设置"
// @Failure     400  {object} httpx.Envelope        "validation_failed：registration_mode 不合法"
// @Failure     401  {object} httpx.Envelope        "unauthorized"
// @Failure     403  {object} httpx.Envelope        "forbidden：需要管理员角色"
// @Router      /api/v1/admin/settings [patch]
func (h *adminHandlers) setSettings(c *gin.Context) {
	var req adminSettingsReq
	if !bindJSON(c, &req) {
		return
	}
	view, err := h.admin.SetSettings(c.Request.Context(), userIDOf(c),
		servicesadmin.SetSettingsInput{RegistrationMode: req.RegistrationMode})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"registration_mode": view.RegistrationMode})
}

// listAudit 处理 GET /admin/audit?action=&page&limit：只有元数据。
//
// @Summary     审计记录
// @Description 分页返回全站审计记录的元数据（api.md 第 11 节、ADR-0005）：只有 action、target_type、target_id、ip、created_at，不含 meta。
// @Tags        管理员
// @Produce     json
// @Security    BearerAuth
// @Param       action query    string false "按动作过滤，如 admin.quota_changed"
// @Param       page   query    int    false "页码，默认 1"
// @Param       limit  query    int    false "每页条数，默认 20，最大 100"
// @Success     200    {object} http.AdminAuditPageDoc
// @Failure     401    {object} httpx.Envelope "unauthorized"
// @Failure     403    {object} httpx.Envelope "forbidden：需要管理员角色"
// @Router      /api/v1/admin/audit [get]
func (h *adminHandlers) listAudit(listAuditCtx *gin.Context) {
	c := listAuditCtx
	page, limit, ok := pageParams(c)
	if !ok {
		return
	}
	items, total, err := h.admin.ListAudit(c.Request.Context(), servicesadmin.ListAuditInput{
		Action: c.Query("action"),
		Page:   page,
		Limit:  limit,
	})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	out := make([]gin.H, 0, len(items))
	for i := range items {
		out = append(out, gin.H{
			"action":      items[i].Action,
			"target_type": items[i].TargetType,
			"target_id":   items[i].TargetID,
			"ip":          items[i].IP,
			"created_at":  items[i].CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	httpx.OKWithMeta(c, http.StatusOK, gin.H{"items": out}, httpx.Meta{
		"total": total, "page": page, "limit": limit,
	})
}

// stats 处理 GET /admin/stats：用户数、请求数、当前挂起数。
//
// @Summary     汇总统计
// @Description 用户数、请求数、当前挂起数（api.md 第 11 节）。
// @Tags        管理员
// @Produce     json
// @Security    BearerAuth
// @Success     200 {object} http.AdminStatsDoc
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     403 {object} httpx.Envelope "forbidden：需要管理员角色"
// @Router      /api/v1/admin/stats [get]
func (h *adminHandlers) stats(c *gin.Context) {
	stats, err := h.admin.GetStats(c.Request.Context())
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{
		"users":         stats.TotalUsers,
		"requests":      stats.TotalRequests,
		"pending_holds": stats.PendingHolds,
	})
}
