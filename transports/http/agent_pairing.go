// 设备配对端点（票 24）：网页把“电脑上打印的配对串”折算成
// {device_name, client_pubkey, client_proof} 提交到这里，服务器纯转发给
// 代理本机验证（pair.request/pair.result）；已配对设备清单只读展示。服务
// 器看不到也不存配对码——证明在浏览器本地用配对码算好才提交。
package http

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/pkg/httpx"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// agentPairReq 是 POST /agent/proxies/{id}/pair 的请求体（票 24）。
type agentPairReq struct {
	DeviceName   string `json:"device_name" binding:"required"`
	ClientPubKey string `json:"client_pubkey" binding:"required"`
	ClientProof  string `json:"client_proof" binding:"required"`
}

// pairProxy 处理 POST /agent/proxies/{id}/pair（票 24）：校验归属（404）
// 与在线（409 agent_offline）后转发；代理验证成功回 {device_id,
// proxy_pubkey, proxy_proof}，验证失败按代理回执回 409（可读文案）。
//
// @Summary     配对一台设备
// @Description 把当前浏览器配对到一台在线的远程助手（票 24）：请求体 {device_name, client_pubkey, client_proof}——三者都由网页在本地用配对串里的配对码算出，配对码本身不上传。校验归属（404）、代理在线（409 agent_offline）；代理本机验证证明并登记设备。回应 {device_id, proxy_pubkey, proxy_proof}：网页先核对 sha256(proxy_pubkey) 与配对串里的指纹一致、再验证 proxy_proof，两项都通过才保存配对。证明不正确回 409（文案区分“没有有效配对码/证明不正确/已锁定”）。
// @Tags        代理
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       id   path string            true  "代理的 public_id"
// @Param       body body agentPairReq     true  "设备名与配对证明"
// @Success     200  {object} http.AgentPairResultDoc
// @Failure     400  {object} httpx.Envelope "validation_failed"
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     404  {object} httpx.Envelope "not_found：代理不存在或不属于当前用户"
// @Failure     409  {object} httpx.Envelope "conflict：代理离线或配对验证未通过"
// @Failure     504  {object} httpx.Envelope "agent_offline：代理未响应"
// @Router      /api/v1/agent/proxies/{id}/pair [post]
func (h *agentHandlers) pairProxy(c *gin.Context) {
	var req agentPairReq
	if !bindJSON(c, &req) {
		return
	}
	// 票 26：配对会把新设备写进代理本机信任清单，属于高危操作，先过
	// 邮箱二次验证（认证由中间件完成，守卫后才是归属校验与转发）。
	if !requireStepUp(c, h.auth, h.log) {
		return
	}
	result, err := h.agents.PairProxy(c.Request.Context(), userIDOf(c), c.Param("id"), agentserver.PairInput{
		DeviceName:   req.DeviceName,
		ClientPubKey: req.ClientPubKey,
		ClientProof:  req.ClientProof,
	})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{
		"device_id":    result.DeviceID,
		"proxy_pubkey": result.ProxyPubKey,
		"proxy_proof":  result.ProxyProof,
	})
}

// listProxyDevices 处理 GET /agent/proxies/{id}/devices（票 24）：该代理
// 最近一次上报的已配对设备清单（只读）；未上报返回 []。
//
// @Summary     已配对设备清单
// @Description 只读展示某远程助手本机登记的已配对设备（票 24）：[{device_id, name, created_at, last_used_at}]。清单来自代理的 devices.report（连接时与配对成功后各推一次）；撤销只能在该电脑上执行（hermes-agent --revoke-device），网页端没有撤销入口。归属校验与代理面板一致（404）。
// @Tags        代理
// @Produce     json
// @Security    BearerAuth
// @Param       id path string true "代理的 public_id"
// @Success     200 {array} http.PairedDeviceDoc
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     404 {object} httpx.Envelope "not_found：代理不存在或不属于当前用户"
// @Router      /api/v1/agent/proxies/{id}/devices [get]
func (h *agentHandlers) listProxyDevices(c *gin.Context) {
	rows, err := h.agents.ListProxyDevices(c.Request.Context(), userIDOf(c), c.Param("id"))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		items = append(items, gin.H{
			"device_id":    row.DeviceID,
			"name":         row.Name,
			"created_at":   row.CreatedAt,
			"last_used_at": row.LastUsedAt,
		})
	}
	httpx.OK(c, http.StatusOK, items)
}
