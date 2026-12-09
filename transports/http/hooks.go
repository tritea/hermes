// Hook 接收接口（api.md 第 4 节）。
package http

import (
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	"git.podcode.net/podcode/hermes/services/ingest"
)

// MaxHookBodyBytes 是 hook 接收接口的请求体上限（system-design 第 6 节
// 的 256 KiB）。配置为 0 时用这个默认值。
const MaxHookBodyBytes int64 = 256 << 10

// ctxHookToken 是上下文键：hook 鉴权通过后写入，处理器从这里取上报 Token。
const ctxHookToken = "hook_token"

// registerHookRoutes 挂 hook 接收接口。体积上限挂在鉴权之前：带
// Content-Length 的超大请求在鉴权查库之前就被 413（tech-doc 的坑），
// 分块传输的在读取时触发，错误经 isBodyTooLarge 识别。
func registerHookRoutes(r gin.IRouter, deps Deps) {
	h := &hookHandlers{ingest: deps.Ingest, log: deps.Log}
	maxBody := deps.MaxHookBodyBytes
	if maxBody <= 0 {
		maxBody = MaxHookBodyBytes
	}
	g := r.Group("/api/v1/hooks", requestMeta(), bodyLimit(maxBody), requireHookToken(deps))
	g.POST("/:event", h.report)
}

// requireHookToken 校验 hermes_ 凭证（api.md 第 3 节）：只有 API Token 能
// 上报 hook 事件，其它凭证形态一律 401 unauthorized；校验交给
// services/token 的 VerifyHookToken。每次都查库，撤销才能立即生效，
// 并盖上最近使用时间与地址（pkg/contextx 的 IP）。
func requireHookToken(deps Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := bearerToken(c.Request.Header.Get("Authorization"))
		if token == "" || !strings.HasPrefix(token, apiTokenPrefix) {
			httpx.Error(c, http.StatusUnauthorized, model.CodeUnauthorized, "API Token 无效或已过期")
			c.Abort()
			return
		}
		tok, err := deps.Token.VerifyHookToken(c.Request.Context(), token)
		if err != nil {
			writeServiceError(c, deps.Log, err)
			c.Abort()
			return
		}
		c.Set(ctxHookToken, tok)
		c.Next()
	}
}

// hookTokenOf 取上下文里的上报 Token；中间件缺失时返回零值，处理器不该走到这条路。
func hookTokenOf(c *gin.Context) model.APIToken {
	if v, ok := c.Get(ctxHookToken); ok {
		if tok, ok := v.(model.APIToken); ok {
			return tok
		}
	}
	return model.APIToken{}
}

type hookHandlers struct {
	ingest *ingest.Service
	log    *slog.Logger
}

// report 接收一条 hook 上报。回应一律 200，响应体是服务端构造的封闭回应。
//
// @Summary     hook 接收
// @Description 接收 Claude Code 上报的一条 Hook 事件（api.md 第 4 节）。请求头带 API Token（Authorization: Bearer hermes_…），请求体是 hook 的原始 JSON，上限 256 KiB 且在鉴权之前检查。
// @Description 处理成功一律 HTTP 200，响应体是服务端构造的封闭回应，不带回决定就是空对象 {}。UserPromptSubmit 记录本地活动并立即返回；PermissionRequest 创建请求并挂起这次调用，直到远程决策、等待窗口结束或对端断开，回应按决策构造（ADR-0004）；同会话的下一个入口事件到达时，之前挂起的请求按“已在本地处理”收尾（回空回应）。Stop、SessionEnd 登记会话与入口后立即回空回应。PreToolUse、SessionStart、Notification 等其它事件只回空回应，不处理、不存储；载荷无法处理（畸形 JSON、缺 session_id）也回 200 和 {}。
// @Description 鉴权失败 401；每个 Token 每分钟 120 次，超限 429 并给出 retry_after。
// @Tags        Hook 接收
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       event path     string               true "事件路径键：user-prompt-submit、permission-request、stop、session-end；其它事件按未处理接受"
// @Success     200   {object} http.HookResponseDoc "封闭回应：空对象 {} 或按决策构造的回应"
// @Failure     401   {object} httpx.Envelope       "unauthorized：凭证缺失、不是 hermes_ 前缀或校验未通过"
// @Failure     413   {object} httpx.Envelope       "payload_too_large：请求体超过 256 KiB"
// @Failure     429   {object} httpx.Envelope       "rate_limited：超过每 Token 每分钟 120 次，meta.retry_after 给出秒数"
// @Router      /api/v1/hooks/{event} [post]
func (h *hookHandlers) report(c *gin.Context) {
	tok := hookTokenOf(c)
	if err := h.ingest.AllowReport(tok.ID); err != nil {
		writeServiceError(c, h.log, err) // 429 rate_limited + meta.retry_after
		return
	}
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		if isBodyTooLarge(err) {
			httpx.Error(c, http.StatusRequestEntityTooLarge, model.CodePayloadTooLarge, "请求体过大")
			return
		}
		// 读不到完整载荷：按“载荷无法处理”放行到空回应，不拖住 Claude Code。
		h.log.Warn("failed to read hook body", "request_id", requestIDOf(c), "err", err)
		c.Data(http.StatusOK, "application/json; charset=utf-8", []byte("{}"))
		return
	}
	resp, _, err := h.ingest.Ingest(c.Request.Context(), ingest.Input{
		EventPath: c.Param("event"),
		Body:      body,
		Token:     tok,
		RequestID: requestIDOf(c),
	})
	if err != nil {
		// Ingest 不返回业务错误；这是防御性兜底，仍以空回应退回。
		h.log.Error("hook ingest failed", "request_id", requestIDOf(c), "err", err)
		writeServiceError(c, h.log, err)
		return
	}
	encoded, err := model.EncodeHookResponse(resp)
	if err != nil {
		// 封闭集合保证这里不会发生；真发生了就回空回应（失败即退回）。
		h.log.Error("hook response encode failed", "kind", resp.Kind, "err", err)
		encoded = []byte("{}")
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", encoded)
}
