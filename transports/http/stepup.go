// 高危操作邮箱二次验证（票 26）的 HTTP 端点与统一守卫。
// 守卫在认证之后调用：账号锁定 → 429 step_up_locked（meta.retry_after），
// 当前登录未解锁/已过期 → 403 step_up_required；通过时服务层滑动续期。
package http

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/pkg/httpx"
	servicesauth "git.podcode.net/podcode/hermes/services/auth"
)

// registerStepUpRoutes 挂二次验证端点，全部要求登录。request/verify 的
// IP 限流在服务层（与认证域其它端点同一做法）。
func registerStepUpRoutes(api gin.IRouter, deps Deps) {
	h := &stepUpHandlers{auth: deps.Auth, log: deps.Log}
	g := api.Group("", requireAuth(deps))
	g.GET("/auth/step-up/status", h.status)
	g.POST("/auth/step-up/request", h.request)
	g.POST("/auth/step-up/verify", h.verify)
	g.POST("/auth/step-up/lock", h.lock)
}

type stepUpHandlers struct {
	auth *servicesauth.Service
	log  *slog.Logger
}

type stepUpVerifyReq struct {
	Code string `json:"code" binding:"required"`
}

// status 返回当前登录的二次验证状态。
//
// @Summary     邮箱安全验证状态
// @Description 返回当前登录是否需要二次验证、是否已解锁、解锁到期时间、账号锁定到期时间与剩余等待秒数。服务端未启用（或未配置 SMTP 安全降级）时 required=false。
// @Tags        认证
// @Produce     json
// @Security    BearerAuth
// @Success     200 {object} httpx.Envelope
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Router      /api/v1/auth/step-up/status [get]
func (h *stepUpHandlers) status(c *gin.Context) {
	st, err := h.auth.StepUpStatus(c.Request.Context(), userIDOf(c), sessionIDOf(c))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, stepUpStatusPayload(st))
}

// request 发送邮箱验证码。
//
// @Summary     发送邮箱安全验证码
// @Description 给当前用户邮箱发一封 6 位一次性验证码（10 分钟有效）。账号锁定中返回 429 step_up_locked 并带 meta.retry_after；同一登录 60 秒内重复发送返回 429 rate_limited。
// @Tags        认证
// @Produce     json
// @Security    BearerAuth
// @Success     202 {object} httpx.Envelope
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     429 {object} httpx.Envelope "step_up_locked / rate_limited"
// @Router      /api/v1/auth/step-up/request [post]
func (h *stepUpHandlers) request(c *gin.Context) {
	if err := h.auth.RequestStepUpCode(c.Request.Context(), userIDOf(c), sessionIDOf(c)); err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusAccepted, struct{}{})
}

// verify 校验验证码并解锁当前登录。
//
// @Summary     校验邮箱安全验证码
// @Description 校验 6 位验证码。通过后当前登录在 30 分钟内可执行高危操作（每次通过守卫滑动续期），返回解锁状态；连续输错达到上限会锁定高危功能并返回 429 step_up_locked。
// @Tags        认证
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       body body     http.StepUpVerifyRequest true "6 位验证码"
// @Success     200  {object} httpx.Envelope
// @Failure     400  {object} httpx.Envelope "validation_failed：验证码不正确、已使用或已过期"
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     429  {object} httpx.Envelope "step_up_locked / rate_limited"
// @Router      /api/v1/auth/step-up/verify [post]
func (h *stepUpHandlers) verify(c *gin.Context) {
	var req stepUpVerifyReq
	if !bindJSON(c, &req) {
		return
	}
	st, err := h.auth.VerifyStepUpCode(c.Request.Context(), userIDOf(c), sessionIDOf(c), req.Code)
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, stepUpStatusPayload(st))
}

// lock 主动重新上锁。
//
// @Summary     立即重新上锁
// @Description 清空当前登录的邮箱安全验证解锁态，下一次高危操作立即重新要求验证，204。
// @Tags        认证
// @Produce     json
// @Security    BearerAuth
// @Success     204 {object} httpx.Envelope
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Router      /api/v1/auth/step-up/lock [post]
func (h *stepUpHandlers) lock(c *gin.Context) {
	if err := h.auth.RelockStepUp(c.Request.Context(), userIDOf(c), sessionIDOf(c)); err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// stepUpStatusPayload 拼公开视图：时间用 RFC3339 UTC，空值为 null。
func stepUpStatusPayload(st servicesauth.StepUpStatus) gin.H {
	payload := gin.H{
		"required":     st.Required,
		"unlocked":     st.Unlocked,
		"expires_at":   nil,
		"locked_until": nil,
		"retry_after":  st.RetryAfter,
	}
	if st.ExpiresAt != nil {
		payload["expires_at"] = st.ExpiresAt.UTC().Format(time.RFC3339)
	}
	if st.LockedUntil != nil {
		payload["locked_until"] = st.LockedUntil.UTC().Format(time.RFC3339)
	}
	return payload
}

// requireStepUp 是受保护处理器里的统一守卫。返回 false 时已写出 429/403，
// 调用方必须立即 return。必须在认证（requireAuth）之后调用。
func requireStepUp(c *gin.Context, authSvc *servicesauth.Service, log *slog.Logger) bool {
	if err := authSvc.RequireStepUp(c.Request.Context(), userIDOf(c), sessionIDOf(c)); err != nil {
		writeServiceError(c, log, err)
		return false
	}
	return true
}
