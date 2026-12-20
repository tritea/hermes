// 只读跟随端点（票 65，spec 决策 79）：POST /api/v1/agent/sessions/follow。
// 让在线远程助手只读跟随一条本机对话或可续开的电脑上的条目——走
// session.follow，不起进程、不占并发名额、不过 60 秒接管守卫。门槛同其余
// 远程动作：已登录 + 邮箱安全验证（组级 requireStepUpGate，处理器内再
// requireStepUp），不要求配对设备签名。
package http

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/pkg/httpx"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// agentFollowReq 是 POST /agent/sessions/follow 的请求体（票 65）：
// local_session_id（本机对话的行 ID）与 session_key + cwd（电脑条目）二选一。
type agentFollowReq struct {
	AgentID        string `json:"agent_id"`
	LocalSessionID string `json:"local_session_id"`
	SessionKey     string `json:"session_key"`
	CWD            string `json:"cwd"`
}

// followSession 处理 POST /agent/sessions/follow（票 65 “看进展”）：校验
// 归属与定位、幂等建只读跟随行，在线时下发 session.follow 并回
// {follow_session_id, online}；离线照建行回 online:false。
//
// @Summary     看进展（只读跟随）
// @Description 让远程助手只读跟随一条本机对话或可续开的电脑上的条目（票 65，spec 决策 79）：body {agent_id, local_session_id?} 或 {agent_id, session_key?, cwd?} 二选一。服务器建一条只读跟随行（归该接入码、建行即 ended、view_only=true；有本机行时 follows_session_id 指向本机行；同键已有非只读远程行时复用该行不改它），在线时预检目录白名单并下发 session.follow（每次调用重发；import_history = 跟随行上没有消息），不起进程、不占并发名额、不过 60 秒守卫；代理离线时照建行、不发帧、online=false，恢复在线后由连接时的 follow 清单自动补齐。回应 {follow_session_id, online}。门槛：邮箱安全验证，不需要配对设备签名；每用户限流与建会话/续开共享令牌桶。
// @Tags        代理
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       body body     http.AgentFollowRequestDoc true "代理与二选一的定位"
// @Success     200  {object} http.AgentFollowResultDoc
// @Failure     400  {object} httpx.Envelope "validation_failed：两种定位都给或都不给"
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     403  {object} httpx.Envelope "step_up_required：未通过邮箱安全验证"
// @Failure     404  {object} httpx.Envelope "not_found：代理或本机行不属于当前用户"
// @Failure     409  {object} httpx.Envelope "conflict：指向的不是本机对话，或会话键非 UUID/cwd 为空；agent_offline：目录不在当前上报的允许文件夹里"
// @Failure     429  {object} httpx.Envelope "rate_limited / step_up_locked"
// @Router      /api/v1/agent/sessions/follow [post]
func (h *agentHandlers) followSession(c *gin.Context) {
	var req agentFollowReq
	if !bindJSON(c, &req) {
		return
	}
	if !requireStepUp(c, h.auth, h.log) {
		return
	}
	res, err := h.agents.FollowLocalSession(c.Request.Context(), userIDOf(c), req.AgentID,
		agentserver.FollowInput{
			LocalSessionID: req.LocalSessionID,
			SessionKey:     req.SessionKey,
			CWD:            req.CWD,
		})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{
		"follow_session_id": res.FollowRowID,
		"online":            res.Online,
	})
}
