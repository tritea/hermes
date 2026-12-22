// 统一发话端点（票 73）：POST /api/v1/agent/conversations/{id}/say。
// 按对话的“谁在驱动”由服务器选路：网页在跑/网页续开走 message.send，
// 电脑在跑/值守挂起走 instruction.interject；请求里带两份签名信封
// （send_auth / interject_auth），服务器只把对应那一份放进对应帧，另一份
// 忽略。门槛与插话/发消息相同：已登录 + 邮箱安全验证（组级
// requireStepUpGate + 处理器内 requireStepUp），共享每用户“发起动作”限流桶。
package http

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// agentSayReq 是 POST /agent/conversations/{id}/say 的请求体（票 73）。
// text 必填（trim 后 1..9000 字符，空/超长由服务层回 400 validation_failed）；
// model/effort 可选（同 message.send 语法）；local_session_id 可选（本机行
// ID，指令路径校验等于解析结果）；send_auth / interject_auth 各是一份形状
// 同 CommandAuth 的签名信封（服务器只验形状，验签在代理本机）。
type agentSayReq struct {
	Text           string                   `json:"text"`
	Model          string                   `json:"model"`
	Effort         string                   `json:"effort"`
	LocalSessionID string                   `json:"local_session_id"`
	SendAuth       *agentserver.CommandAuth `json:"send_auth,omitempty"`
	InterjectAuth  *agentserver.CommandAuth `json:"interject_auth,omitempty"`
}

// sayConversation 处理 POST /agent/conversations/{id}/say（票 73）：校验后由
// 服务器按对话的“谁在驱动”选路，200 返回 {route, instruction}（instruction
// 只在指令路径非空，网页路径为 null）。
//
// @Summary     统一发话（服务器自动选路）
// @Description 给一条对话发一句话（票 73）：路径的 {id} 是对话任一成员行 ID，服务器按 ConversationOf 给出的“谁在驱动”选路——web_running 网页在跑直写网页行（message.send，用 send_auth）；local_running 且有本机行走 instruction.interject（interject_auth，代理写进收件箱回 delivered_via=inbox 则建已送达指令、route=inbox，退回则排队 route=queued）；local_waiting 值守挂起走 instruction.interject（hook_only=true，排队 route=queued）；local_running 无本机行（窗口推断）或 none 走 message.send 自动续开（route=web_resume）。请求带两份签名信封 send_auth / interject_auth，服务器只把对应那一份放进对应帧、另一份忽略；local_session_id 与解析出的本机行不等回 409 conflict。200 返回 {route, instruction}（route 是 web_direct|web_resume|inbox|queued 的事后结果；instruction 只在指令路径非空，与指令列表条目同形，网页路径为 null）。正文空/超 9000、model/effort 语法错、任一提供的 auth 形状不全 400 validation_failed；指令路径未通过电脑验证（未配对/签名无效）403 forbidden；行不存在或不属当前用户 404 not_found；agent_id 为空、指令路径同行已有插话在途、local_session_id 不等、网页路径没有网页行、model/effort 与网页行当前值不一致、代理回 agent_paused/mode_off/unknown_frame 409 conflict；代理离线/目录不在允许文件夹 409 agent_offline；服务器或代理限流 429 rate_limited；指令往返 15 秒无应答 504 agent_offline。门槛：登录 + 邮箱安全验证 +（指令路径）设备签名经电脑验证；每用户限流与建会话/续开/看进展/插话/发消息共享。
// @Tags        代理
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       id   path     string                    true "对话任一成员行 ID"
// @Param       body body     http.AgentSayRequestDoc   true "统一发话请求"
// @Success     200  {object} httpx.Envelope{data=http.AgentSayResultDoc}
// @Failure     400  {object} httpx.Envelope "validation_failed"
// @Failure     401  {object} httpx.Envelope "unauthorized / email_not_verified"
// @Failure     403  {object} httpx.Envelope "step_up_required / forbidden"
// @Failure     404  {object} httpx.Envelope "not_found"
// @Failure     409  {object} httpx.Envelope "conflict / agent_offline"
// @Failure     429  {object} httpx.Envelope "rate_limited"
// @Failure     504  {object} httpx.Envelope "agent_offline：电脑没有回应"
// @Failure     500  {object} httpx.Envelope "internal"
// @Router      /api/v1/agent/conversations/{id}/say [post]
func (h *agentHandlers) sayConversation(c *gin.Context) {
	var req agentSayReq
	if !bindJSON(c, &req) {
		return
	}
	if !requireStepUp(c, h.auth, h.log) {
		return
	}
	res, err := h.agents.Say(c.Request.Context(), userIDOf(c), agentserver.SayInput{
		SessionID:      c.Param("id"),
		Text:           req.Text,
		Model:          req.Model,
		Effort:         req.Effort,
		LocalSessionID: req.LocalSessionID,
		SendAuth:       req.SendAuth,
		InterjectAuth:  req.InterjectAuth,
	})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	var instruction *model.InstructionView
	if res.Instruction != nil {
		view := model.InstructionViewOf(*res.Instruction)
		instruction = &view
	}
	httpx.OK(c, http.StatusOK, gin.H{"route": res.Route, "instruction": instruction})
}
