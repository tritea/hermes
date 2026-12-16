// 需要登录的认证接口：当前用户、登录列表、下线与改密码（api.md 第 5 节）。
package http

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/pkg/httpx"
)

// registerSessionRoutes 挂受保护接口：requireAuth 通过后处理器从上下文
// 取属主与所属登录。
func registerSessionRoutes(api gin.IRouter, deps Deps) {
	h := &authHandlers{account: deps.Account, auth: deps.Auth, log: deps.Log}
	g := api.Group("", requireAuth(deps), requireStepUpGate(deps))
	g.GET("/auth/me", h.me)
	g.GET("/auth/sessions", h.listSessions)
	g.DELETE("/auth/sessions/:id", h.revokeSession)
	g.POST("/auth/change-password", h.changePassword)
}

// me 当前用户视图。
//
// @Summary     当前用户
// @Description 返回当前登录用户的用户与设置，形态与登录回应里的 user 一致（api.md 第 5 节）。
// @Tags        认证
// @Produce     json
// @Security    BearerAuth
// @Success     200 {object} httpx.Envelope{data=http.MeResponse}
// @Failure     401 {object} httpx.Envelope "unauthorized：请先登录"
// @Router      /api/v1/auth/me [get]
func (h *authHandlers) me(c *gin.Context) {
	user, settings, err := h.auth.CurrentUser(c.Request.Context(), userIDOf(c))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"user": userPayload(*user, *settings)})
}

// listSessions 登录列表。
//
// @Summary     登录列表
// @Description 属主仍在有效的登录：浏览器标识、IP、登录时间、最近活跃与是否是当前这一条（api.md 第 5 节）。
// @Tags        认证
// @Produce     json
// @Security    BearerAuth
// @Success     200 {object} httpx.Envelope{data=[]http.SessionItem}
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Router      /api/v1/auth/sessions [get]
func (h *authHandlers) listSessions(c *gin.Context) {
	items, err := h.auth.ListSessions(c.Request.Context(), userIDOf(c), sessionIDOf(c))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	out := make([]gin.H, 0, len(items))
	for _, it := range items {
		out = append(out, gin.H{
			"id":           it.ID,
			"user_agent":   it.UserAgent,
			"ip":           it.IP,
			"created_at":   it.CreatedAt.UTC().Format(time.RFC3339),
			"last_seen_at": it.LastSeenAt.UTC().Format(time.RFC3339),
			"is_current":   it.IsCurrent,
		})
	}
	httpx.OK(c, http.StatusOK, out)
}

// revokeSession 下线另一条登录。
//
// @Summary     下线登录
// @Description 吊销指定的另一条登录，204。下线当前登录返回 409 conflict，应走退出接口；目标不存在或不属于当前用户按 404（api.md 第 1 节）。
// @Tags        认证
// @Security    BearerAuth
// @Param       id  path     string true "登录 ID"
// @Success     204 {object} httpx.Envelope
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     404 {object} httpx.Envelope "not_found：登录不存在，或不属于当前用户"
// @Failure     409 {object} httpx.Envelope "conflict：不能下线当前登录"
// @Router      /api/v1/auth/sessions/{id} [delete]
func (h *authHandlers) revokeSession(c *gin.Context) {
	err := h.auth.RevokeSession(c.Request.Context(), userIDOf(c), sessionIDOf(c), c.Param("id"))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	c.Status(http.StatusNoContent)
}

type changePasswordReq struct {
	CurrentPassword string `json:"current_password" binding:"required"`
	NewPassword     string `json:"new_password" binding:"required"`
}

// changePassword 修改口令。
//
// @Summary     修改口令
// @Description 校验当前口令后落新口令，其它登录全部下线，204（api.md 第 5 节）。
// @Tags        认证
// @Accept      json
// @Security    BearerAuth
// @Param       body body     http.ChangePasswordRequest true "当前口令与新口令"
// @Success     204  {object} httpx.Envelope
// @Failure     400  {object} httpx.Envelope "validation_failed：当前口令不正确，或新口令不合法"
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Router      /api/v1/auth/change-password [post]
func (h *authHandlers) changePassword(c *gin.Context) {
	var req changePasswordReq
	if !bindJSON(c, &req) {
		return
	}
	if !requireStepUp(c, h.auth, h.log) {
		return
	}
	err := h.auth.ChangePassword(c.Request.Context(), userIDOf(c), sessionIDOf(c),
		req.CurrentPassword, req.NewPassword)
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	c.Status(http.StatusNoContent)
}
