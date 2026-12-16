// 浏览器推送接口（api.md 第 10 节）：VAPID 公钥查询与推送订阅的登记、
// 撤销。全部要求登录；VAPID 未配置时推送静默禁用——公钥查询 404，
// 订阅接口照常受理（登记不报错，分发器侧没有可用渠道时行会被取消）。
package http

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	servicesnotify "git.podcode.net/podcode/hermes/services/notify"
)

// registerPushRoutes 挂推送接口。
func registerPushRoutes(api gin.IRouter, deps Deps) {
	h := &pushHandlers{notify: deps.Notify, vapidPublicKey: deps.VAPIDPublicKey, log: deps.Log}
	g := api.Group("/push", requestMeta(), requireAuth(deps), requireStepUpGate(deps))
	g.GET("/vapid-key", h.vapidKey)
	g.POST("/subscriptions", h.subscribe)
	g.DELETE("/subscriptions", h.unsubscribe)
}

type pushHandlers struct {
	notify         *servicesnotify.Service
	vapidPublicKey string
	log            *slog.Logger
}

// vapidKey 处理 GET /push/vapid-key（api.md 第 10 节）：没有配置 VAPID
// 时 404，前端据此降级（隐藏推送登记入口，不报错）。
//
// @Summary     VAPID 公钥
// @Description 返回浏览器推送的 VAPID 公钥（base64url）。服务端没有配置 webpush.vapid_* 时返回 404：推送未启用，前端降级隐藏登记入口（api.md 第 10 节）。
// @Tags        推送
// @Produce     json
// @Security    BearerAuth
// @Success     200 {object} httpx.Envelope{data=http.VapidKeyDoc}
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     403 {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Failure     404 {object} httpx.Envelope "not_found：推送未配置"
// @Router      /api/v1/push/vapid-key [get]
func (h *pushHandlers) vapidKey(c *gin.Context) {
	if h.vapidPublicKey == "" {
		httpx.Error(c, http.StatusNotFound, model.CodeNotFound, "资源不存在")
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"public_key": h.vapidPublicKey})
}

// subscribeReq 是订阅登记请求体（api.md 第 10 节）。
type subscribeReq struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256DH string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

// subscribe 处理 POST /push/subscriptions：校验形态（endpoint 是 https
// URL、两个密钥非空 base64url）后登记。同一浏览器重复登记同一 endpoint
// 是更新密钥；别人的 endpoint 是 409。
//
// @Summary     登记推送订阅
// @Description 登记一条浏览器推送订阅：endpoint 与 p256dh/auth 密钥（api.md 第 10 节）。同一 endpoint 重复登记按更新处理；endpoint 已属于其它用户返回 409 conflict。
// @Tags        推送
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       body body     http.PushSubscriptionRequest true "endpoint 与密钥"
// @Success     201  {object} httpx.Envelope
// @Failure     400  {object} httpx.Envelope "validation_failed：形态不合法"
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     403  {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Failure     409  {object} httpx.Envelope "conflict：endpoint 已属于其它用户"
// @Router      /api/v1/push/subscriptions [post]
func (h *pushHandlers) subscribe(c *gin.Context) {
	var req subscribeReq
	if !bindJSON(c, &req) {
		return
	}
	if issues := model.ValidatePushSubscription(req.Endpoint, req.Keys.P256DH, req.Keys.Auth); len(issues) > 0 {
		details := make([]httpx.FieldError, 0, len(issues))
		for _, issue := range issues {
			details = append(details, httpx.FieldError{Field: issue.Field, Rule: issue.Rule})
		}
		httpx.ErrorWithDetails(c, http.StatusBadRequest, model.CodeValidationFailed, "请求参数不合法", details)
		return
	}
	if err := h.notify.SubscribePush(c.Request.Context(), userIDOf(c), req.Endpoint, req.Keys.P256DH, req.Keys.Auth); err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusCreated, gin.H{})
}

// unsubscribeReq 是撤销订阅请求体：按 endpoint 定位。
type unsubscribeReq struct {
	Endpoint string `json:"endpoint" binding:"required"`
}

// unsubscribe 处理 DELETE /push/subscriptions（api.md 第 10 节）：幂等，
// 恒 204。
//
// @Summary     撤销推送订阅
// @Description 撤销属主的一条推送订阅，204。幂等：endpoint 不存在或已属于其它用户时也 204，不泄露是否存在（api.md 第 1 节）。
// @Tags        推送
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       body body     http.UnsubscribeRequest true "endpoint"
// @Success     204  {object} httpx.Envelope
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     403  {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Router      /api/v1/push/subscriptions [delete]
func (h *pushHandlers) unsubscribe(c *gin.Context) {
	var req unsubscribeReq
	if !bindJSON(c, &req) {
		return
	}
	if err := h.notify.UnsubscribePush(c.Request.Context(), userIDOf(c), req.Endpoint); err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	c.Status(http.StatusNoContent)
}
