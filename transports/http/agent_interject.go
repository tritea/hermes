// 插话端点（票 67，ADR-0018）：POST /api/v1/agent/sessions/interject。
// 给只读形态的对话留一句话，经在线远程助手往返验签后才入队（指令挂在本机
// 行上，一轮结束时送达）。门槛与发消息相同：已登录 + 邮箱安全验证（组级
// requireStepUpGate，处理器内再 requireStepUp）+ 设备签名经代理本机验证
// （服务器只验信封形状）。限流与建会话/续开/看进展/发消息共享每用户桶。
package http

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// agentInterjectReq 是 POST /agent/sessions/interject 的请求体（票 67）：
// session_id 是页面上的行 ID（本机行或只读跟随行都行，服务器解析本机行）；
// agent_id 是远程助手的公开 ID；auth 是指令签名信封（可选字段，要求签名
// 的助手必带）。
type agentInterjectReq struct {
	SessionID string                   `json:"session_id" binding:"required"`
	AgentID   string                   `json:"agent_id" binding:"required"`
	Text      string                   `json:"text" binding:"required"`
	Auth      *agentserver.CommandAuth `json:"auth,omitempty"`
}

// interjectSession 处理 POST /agent/sessions/interject（票 67）：校验后经
// 往返验签入队，201 返回指令对象（与指令列表条目同形）。
//
// @Summary     插话（留给电脑上的对话）
// @Description 给一条只读形态的对话留一句话（票 67，spec 决策 76）：服务器把它作为一帧签名的 instruction.interject 发给网页选定的那台在线远程助手，代理走与发消息完全相同的入口门（急停、模式、每小时限额、要求签名时验签），通过后回应答，服务器此时才把指令入队（挂在本机行上，一轮结束时送达）。票 69 起代理可能已把话写进电脑上该会话的收件箱（立即送达）：此时 201 直接是已送达形态（status=delivered、delivered_via=inbox、delivered_at 非空），否则照旧是排队形态。请求体 {session_id, agent_id, text, auth?}：session_id 是页面上的行 ID（本机行或只读跟随行都行），agent_id 与"看进展"同一个。201 返回指令对象（与指令列表条目同形）。正文为空或超 9000 字符、信封形状不全 400；未通过电脑的验证（未配对/签名无效）403 forbidden；行或代理不属当前用户 404；已接管的代理行、同键没有本机行（没装 hook）、同行已有插话在途、目录不在允许的文件夹、agent_paused/mode_off 409 conflict；代理离线 409 agent_offline；老代理不认识帧 409 conflict"请先更新"；15 秒无应答 504 agent_offline。门槛：邮箱安全验证 + 设备签名经电脑验证；每用户限流与建会话/续开/看进展/发消息共享。
// @Tags        代理
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       body body     http.AgentInterjectRequestDoc true "插话请求"
// @Success     201  {object} httpx.Envelope{data=http.InstructionItem}
// @Failure     400  {object} httpx.Envelope "validation_failed"
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     403  {object} httpx.Envelope "step_up_required / forbidden"
// @Failure     404  {object} httpx.Envelope "not_found"
// @Failure     409  {object} httpx.Envelope "conflict / agent_offline"
// @Failure     429  {object} httpx.Envelope "rate_limited"
// @Failure     504  {object} httpx.Envelope "agent_offline：电脑没有回应"
// @Router      /api/v1/agent/sessions/interject [post]
func (h *agentHandlers) interjectSession(c *gin.Context) {
	var req agentInterjectReq
	if !bindJSON(c, &req) {
		return
	}
	if !requireStepUp(c, h.auth, h.log) {
		return
	}
	instruction, err := h.agents.Interject(c.Request.Context(), userIDOf(c), agentserver.InterjectInput{
		SessionID: req.SessionID,
		AgentID:   req.AgentID,
		Text:      req.Text,
		Auth:      req.Auth,
	})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusCreated, model.InstructionViewOf(*instruction))
}
