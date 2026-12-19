// 对话内切换模型与推理强度（票 58，spec 决策 66）：POST /sessions/{id}/model。
// 与发消息同组限流，处理器内 requireStepUp；服务器同步等代理应答（≤10 秒），
// 成功后返回与 GET /sessions/{id} 同形的详情（网页据此刷新头部）。
package http

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/pkg/httpx"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// switchModelReq 是 POST /sessions/{id}/model 的请求体（票 58）。
type switchModelReq struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
	// Auth 是已配对设备的指令签名信封（票 24）：透传到 session.set_model
	// 帧（服务器只验形状，验签在本机代理）。
	Auth *agentserver.CommandAuth `json:"auth,omitempty"`
}

// switchModel 处理 POST /sessions/{id}/model（票 58）：切换一条远程会话的
// 模型/推理强度，下一轮生效。会话未知或不属当前用户 404；代理离线、
// 取值不在清单、已有切换在途 409；代理 10 秒未回应 504；代理侧的
// model_not_allowed / unknown_frame / 配对与签名错误按约定映射。
//
// @Summary     切换远程会话的模型与推理强度
// @Description 切换属主一条远程会话（source=agent）的模型与推理强度（票 58，spec 决策 66）：下一轮生效，不打断正在跑的轮次。body {model?, effort?, auth?}；取值必须是该助手当前上报清单里的一项（权威判定在电脑上的远程助手）。服务器经代理通道下发 session.set_model 并同步等待 session.model_result（上限 10 秒），成功后返回与 GET /sessions/{id} 同形的详情。会话未知或不属于当前用户 404；远程助手离线、取值不在清单、已有切换在途 409 conflict；代理未回应 504 agent_offline；配对/签名验证失败 403 forbidden；老代理不认识该帧时 409 conflict（请先更新远程助手）。
// @Tags        会话
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       id   path     string true "会话行 ID"
// @Param       body body     http.AgentModelSwitchRequestDoc true "模型、推理强度与签名信封"
// @Success     200  {object} http.SessionDetailDoc
// @Failure     400  {object} httpx.Envelope "validation_failed：model/effort 语法不合法"
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     403  {object} httpx.Envelope "forbidden：没有通过电脑的验证，请重新配对"
// @Failure     404  {object} httpx.Envelope "not_found：会话不存在或不属于当前用户"
// @Failure     409  {object} httpx.Envelope "conflict/agent_offline：取值不在清单、切换在途或代理离线"
// @Failure     504  {object} httpx.Envelope "agent_offline：电脑没有回应"
// @Router      /api/v1/sessions/{id}/model [post]
func (h *sessionViewHandlers) switchModel(c *gin.Context) {
	var req switchModelReq
	if !bindJSON(c, &req) {
		return
	}
	if !requireStepUp(c, h.auth, h.log) {
		return
	}
	_, err := h.agents.SwitchSessionModel(c.Request.Context(), userIDOf(c), c.Param("id"),
		agentserver.ModelChoice{Model: req.Model, Effort: req.Effort}, req.Auth)
	if err != nil {
		// 客户端断开时没有必要（也写不出去）再回错误：等待表项已由服务层清理。
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return
		}
		writeServiceError(c, h.log, err)
		return
	}
	// 与 GET /sessions/{id} 同形：切换成功后行即新值（顺序保证见 plan §2.6）。
	view, queued, err := h.sessions.Get(c.Request.Context(), userIDOf(c), c.Param("id"))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, sessionDetailView(view, queued))
}
