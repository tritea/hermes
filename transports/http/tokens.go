// API Token 接口：创建（明文只显示一次）、列表、撤销与 hook-config 模板
// （api.md 第 6 节）。全部要求登录；hermes_ 凭证在 requireAuth 就被
// 403 拒绝（api.md 第 3 节）。
package http

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/pkg/httpx"
	servicestoken "git.podcode.net/podcode/hermes/services/token"
)

// createTokenReq 是创建请求：名称的业务规则（1 到 64 个字符）由服务层
// 校验，绑定层只要求必填（与认证接口同一分工）。
type createTokenReq struct {
	Name string `json:"name" binding:"required"`
}

// registerTokenRoutes 挂 Token 接口：requireAuth 通过后处理器从上下文取属主。
func registerTokenRoutes(api gin.IRouter, deps Deps) {
	h := &tokenHandlers{tokens: deps.Token, log: deps.Log}
	g := api.Group("", requireAuth(deps))
	g.POST("/tokens", h.create)
	g.GET("/tokens", h.list)
	g.GET("/tokens/hook-config", h.hookConfig)
	g.DELETE("/tokens/:id", h.revoke)
}

type tokenHandlers struct {
	tokens *servicestoken.Service
	log    *slog.Logger
}

// create 创建 API Token。
//
// @Summary     创建 API Token
// @Description 为当前用户创建一条命名的 API Token。`token` 是明文 hermes_<public_id>_<secret>，只在这次回应里出现，服务端只存散列（api.md 第 6 节）。每个用户最多 20 个有效 Token，超出返回 409。
// @Tags        API Token
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       body body     http.CreateTokenRequest true "名称，1 到 64 个字符"
// @Success     201  {object} httpx.Envelope{data=http.CreateTokenResponse}
// @Failure     400  {object} httpx.Envelope "validation_failed：名称不合法"
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     403  {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Failure     409  {object} httpx.Envelope "conflict：有效 Token 已达上限"
// @Router      /api/v1/tokens [post]
func (h *tokenHandlers) create(c *gin.Context) {
	var req createTokenReq
	if !bindJSON(c, &req) {
		return
	}
	issued, err := h.tokens.Create(c.Request.Context(), userIDOf(c), req.Name)
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusCreated, gin.H{
		"id":         issued.Token.ID,
		"name":       issued.Token.Name,
		"token":      issued.Plaintext,
		"created_at": issued.Token.CreatedAt.UTC().Format(time.RFC3339),
	})
}

// list 列出属主的 API Token。
//
// @Summary     API Token 列表
// @Description 列出属主的全部 Token：id、名称、public_id 与时间；永远没有明文。已吊销的也在列表里，带 revoked_at（api.md 第 6 节）。
// @Tags        API Token
// @Produce     json
// @Security    BearerAuth
// @Success     200 {object} httpx.Envelope{data=[]http.APITokenItem}
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     403 {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Router      /api/v1/tokens [get]
func (h *tokenHandlers) list(c *gin.Context) {
	items, err := h.tokens.List(c.Request.Context(), userIDOf(c))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	out := make([]gin.H, 0, len(items))
	for _, it := range items {
		out = append(out, gin.H{
			"id":           it.ID,
			"name":         it.Name,
			"public_id":    it.PublicID,
			"created_at":   it.CreatedAt.UTC().Format(time.RFC3339),
			"last_used_at": rfc3339OrNull(it.LastUsedAt),
			"revoked_at":   rfc3339OrNull(it.RevokedAt),
		})
	}
	httpx.OK(c, http.StatusOK, out)
}

// revoke 吊销 API Token。
//
// @Summary     吊销 API Token
// @Description 吊销属主的一条 Token，204。吊销立即生效：之后用这条 Token 上报 hook 事件一律 401。目标不存在、不属于当前用户或已吊销都按 404（api.md 第 1 节）。
// @Tags        API Token
// @Security    BearerAuth
// @Param       id  path     string true "Token ID"
// @Success     204 {object} httpx.Envelope
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     403 {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Failure     404 {object} httpx.Envelope "not_found：Token 不存在，或不属于当前用户"
// @Router      /api/v1/tokens/{id} [delete]
func (h *tokenHandlers) revoke(c *gin.Context) {
	err := h.tokens.Revoke(c.Request.Context(), userIDOf(c), c.Param("id"))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// hookConfig 返回可拷贝的 hook 配置模板。
//
// @Summary     hook 配置模板
// @Description 返回四组事件（UserPromptSubmit、PermissionRequest、Stop、SessionEnd）的 hook 配置模板与说明。模板里的 Authorization 是占位符 Bearer __TOKEN__，由页面用创建时拿到的明文替换；服务端不保存明文，事后无法再生成带 Token 的配置（api.md 第 6 节）。超时值按属主自己的等待窗口与追问窗口计算。
// @Tags        API Token
// @Produce     json
// @Security    BearerAuth
// @Success     200 {object} httpx.Envelope{data=model.HookConfig}
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     403 {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Router      /api/v1/tokens/hook-config [get]
func (h *tokenHandlers) hookConfig(c *gin.Context) {
	cfg, err := h.tokens.HookConfig(c.Request.Context(), userIDOf(c))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, cfg)
}

// rfc3339OrNull 把可空时间变成 RFC3339 UTC 字符串或 null。
func rfc3339OrNull(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}
