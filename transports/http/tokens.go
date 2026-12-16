// API Token 接口：创建（明文只显示一次）、列表、值守策略更新、撤销与
// hook-config 模板（api.md 第 6 节）。全部要求登录；hermes_ 凭证在
// requireAuth 就被 403 拒绝（api.md 第 3 节）。
package http

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	servicesauth "git.podcode.net/podcode/hermes/services/auth"
	servicestoken "git.podcode.net/podcode/hermes/services/token"
)

// createTokenReq 是创建请求：名称的业务规则（1 到 64 个字符）与用途的
// 封闭词汇由服务层校验，绑定层只要求必填（与认证接口同一分工）。值守
// 策略可选，缺省为 watch_mode=false、全部事件接入、挂起 60 秒；purpose
// 可选（hooks|agent，缺省 hooks，票 01）。
type createTokenReq struct {
	Name            string           `json:"name" binding:"required"`
	Purpose         string           `json:"purpose"`
	WatchMode       *bool            `json:"watch_mode"`
	EventPolicy     *map[string]bool `json:"event_policy"`
	StopHoldSeconds *int             `json:"stop_hold_seconds"`
}

// updateTokenPolicyReq 是 PATCH /tokens/{id} 的请求体：非 nil 字段生效，
// 至少给出一个。event_policy 是整张接入映射的替换值。
type updateTokenPolicyReq struct {
	WatchMode       *bool            `json:"watch_mode"`
	EventPolicy     *map[string]bool `json:"event_policy"`
	StopHoldSeconds *int             `json:"stop_hold_seconds"`
}

// registerTokenRoutes 挂 Token 接口：requireAuth 通过后处理器从上下文取属主。
func registerTokenRoutes(api gin.IRouter, deps Deps) {
	h := &tokenHandlers{tokens: deps.Token, auth: deps.Auth, log: deps.Log}
	g := api.Group("", requireAuth(deps), requireStepUpGate(deps))
	g.POST("/tokens", h.create)
	g.GET("/tokens", h.list)
	g.GET("/tokens/hook-config", h.hookConfig)
	g.PATCH("/tokens/:id", h.updatePolicy)
	g.DELETE("/tokens/:id", h.revoke)
}

type tokenHandlers struct {
	tokens *servicestoken.Service
	auth   *servicesauth.Service
	log    *slog.Logger
}

// create 创建 API Token。
//
// @Summary     创建 API Token
// @Description 为当前用户创建一条命名的 API Token。`token` 是明文 hermes_<public_id>_<secret>，只在这次回应里出现，服务端只存散列（api.md 第 6 节）。可选用途 purpose：hooks（默认，本机 hook 上报）或 agent（远程代理接入，api.md 第 7.1 节），未知取值 400。可选值守策略：watch_mode 默认 false；event_policy 是四个事件键（permission-request、stop、user-prompt-submit、session-end）到 bool 的映射，缺省键视为接入，未知键 400；stop_hold_seconds 默认 300，范围 15-600。每个用户最多 20 个有效 Token，超出返回 409。
// @Tags        API Token
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       body body     http.CreateTokenRequest true "名称、可选用途与可选值守策略"
// @Success     201  {object} httpx.Envelope{data=http.CreateTokenResponse}
// @Failure     400  {object} httpx.Envelope "validation_failed：名称、用途或值守策略不合法"
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     403  {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Failure     409  {object} httpx.Envelope "conflict：有效 Token 已达上限"
// @Router      /api/v1/tokens [post]
func (h *tokenHandlers) create(c *gin.Context) {
	var req createTokenReq
	if !bindJSON(c, &req) {
		return
	}
	if !requireStepUp(c, h.auth, h.log) {
		return
	}
	issued, err := h.tokens.Create(c.Request.Context(), userIDOf(c), servicestoken.CreateInput{
		Name:            req.Name,
		Purpose:         req.Purpose,
		WatchMode:       req.WatchMode,
		EventPolicy:     derefPolicy(req.EventPolicy),
		StopHoldSeconds: req.StopHoldSeconds,
	})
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
// @Description 列出属主的全部 Token：id、名称、public_id、用途（purpose：hooks|agent）、时间与值守策略（watch_mode、event_policy、stop_hold_seconds）；永远没有明文。event_policy 总是补齐四个事件键，缺省视为接入。已吊销的也在列表里，带 revoked_at（api.md 第 6 节）。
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
			"id":                it.ID,
			"name":              it.Name,
			"public_id":         it.PublicID,
			"purpose":           it.Purpose,
			"watch_mode":        it.WatchMode,
			"event_policy":      it.EventPolicy,
			"stop_hold_seconds": it.StopHoldSeconds,
			"created_at":        it.CreatedAt.UTC().Format(time.RFC3339),
			"last_used_at":      rfc3339OrNull(it.LastUsedAt),
			"revoked_at":        rfc3339OrNull(it.RevokedAt),
		})
	}
	httpx.OK(c, http.StatusOK, out)
}

// updatePolicy 部分更新 API Token 的值守策略。
//
// @Summary     更新 API Token 值守策略
// @Description 部分更新属主一条 Token 的值守策略，返回更新后的 Token（字段与列表条目一致）。watch_mode 是值守开关；event_policy 是四个事件键（permission-request、stop、user-prompt-submit、session-end）到 bool 的映射，缺省键视为接入，出现未知键返回 400；stop_hold_seconds 范围 15-600。修改立即生效，不需要重启 Claude Code。目标不存在或不属于当前用户返回 404（api.md 第 1、6 节）。
// @Tags        API Token
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       id   path     string                        true "Token ID"
// @Param       body body     http.UpdateTokenPolicyRequest true "要更新的策略字段，至少一个"
// @Success     200  {object} httpx.Envelope{data=http.APITokenItem}
// @Failure     400  {object} httpx.Envelope "validation_failed：取值超出范围、事件键未知或没有任何字段"
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     403  {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Failure     404  {object} httpx.Envelope "not_found：Token 不存在，或不属于当前用户"
// @Router      /api/v1/tokens/{id} [patch]
func (h *tokenHandlers) updatePolicy(c *gin.Context) {
	var req updateTokenPolicyReq
	if !bindJSON(c, &req) {
		return
	}
	row, err := h.tokens.UpdatePolicy(c.Request.Context(), userIDOf(c), c.Param("id"),
		servicestoken.PolicyInput{
			WatchMode:       req.WatchMode,
			EventPolicy:     req.EventPolicy,
			StopHoldSeconds: req.StopHoldSeconds,
		})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	policy := row.Policy()
	httpx.OK(c, http.StatusOK, gin.H{
		"id":                row.ID,
		"name":              row.Name,
		"public_id":         row.PublicID,
		"watch_mode":        policy.WatchMode,
		"event_policy":      policy.EventPolicy,
		"stop_hold_seconds": policy.StopHoldSeconds,
		"created_at":        row.CreatedAt.UTC().Format(time.RFC3339),
		"last_used_at":      rfc3339OrNull(row.LastUsedAt),
		"revoked_at":        rfc3339OrNull(row.RevokedAt),
	})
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
// @Description 返回 hook 配置模板与说明（api.md 第 4、6 节）。指定 token_id 时核心事件只包含该 Token 接入的——未接入的核心事件不会出现在模板里；值守开启时 Stop 的超时按 stop_hold_seconds 加 30 秒计算。events 清单始终带出两个附加提醒事件（stop-failure、notification，非必需）：extras 里点名的才写进模板（stop-failure 超时 30 秒、notification 10 秒），它们只提醒、不能远程决策。未指定 token_id 时返回全部核心事件，并在 note 里说明如何按 Token 过滤。模板里的 Authorization 是占位符 Bearer __TOKEN__，由页面用创建时拿到的明文替换；服务端不保存明文，事后无法再生成带 Token 的配置。
// @Tags        API Token
// @Produce     json
// @Security    BearerAuth
// @Param       token_id query    string false "Token ID；给出时按该 Token 的事件接入策略过滤模板"
// @Param       extras   query    string false "附加提醒事件的路径键，逗号分隔（stop-failure、notification）；点名的才写进模板"
// @Success     200      {object} httpx.Envelope{data=model.HookConfig}
// @Failure     401      {object} httpx.Envelope "unauthorized"
// @Failure     403      {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Failure     404      {object} httpx.Envelope "not_found：Token 不存在，或不属于当前用户"
// @Router      /api/v1/tokens/hook-config [get]
func (h *tokenHandlers) hookConfig(c *gin.Context) {
	cfg, err := h.tokens.HookConfig(c.Request.Context(), userIDOf(c), c.Query("token_id"), extrasOf(c))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, cfg)
}

// extrasOf 取 extras 查询参数里的附加提醒事件键：逗号分隔的路径键。只认
// stop-failure 与 notification，其余段忽略——这是模板生成器的附加选项，
// 不是状态改动，未知键不值得一次 400。
func extrasOf(c *gin.Context) []string {
	raw := c.Query("extras")
	if raw == "" {
		return nil
	}
	keys := make([]string, 0, 2)
	for _, part := range strings.Split(raw, ",") {
		key := strings.TrimSpace(part)
		if key == model.HookPathStopFailure || key == model.HookPathNotification {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return keys
}

// derefPolicy 把可选的接入映射解引用成创建输入：nil 表示未给出（全部接入）。
func derefPolicy(policy *map[string]bool) map[string]bool {
	if policy == nil {
		return nil
	}
	return *policy
}

// rfc3339OrNull 把可空时间变成 RFC3339 UTC 字符串或 null。
func rfc3339OrNull(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}
