// 指令接口（api.md 第 8 节）：会话的指令列表、下指令与撤销排队指令。
// 全部要求登录；hermes_ 凭证在 requireAuth 就被 403 拒绝（api.md 第 3 节）；
// 非属主的会话与指令一律 404（api.md 第 1 节）。
package http

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	servicesauth "git.podcode.net/podcode/hermes/services/auth"
	"git.podcode.net/podcode/hermes/services/instructions"
)

// registerInstructionRoutes 挂指令接口：requireAuth 通过后处理器从上下文
// 取属主。/sessions/{id}/instructions 与 /instructions/{id} 同组。
func registerInstructionRoutes(api gin.IRouter, deps Deps) {
	h := &instructionHandlers{instructions: deps.Instructions, auth: deps.Auth, log: deps.Log}
	g := api.Group("", requireAuth(deps), requireStepUpGate(deps))
	g.GET("/sessions/:id/instructions", h.list)
	g.POST("/sessions/:id/instructions", h.create)
	g.DELETE("/instructions/:id", h.revoke)
}

// instructionsService 是指令接口的能力，由 services/instructions.Service 实现。
type instructionsService interface {
	CreateWithDelivery(ctx context.Context, userID, sessionID, body, via string, onStop, onPrompt bool) (*model.Instruction, error)
	List(ctx context.Context, userID, sessionID string) ([]model.Instruction, error)
	Cancel(ctx context.Context, userID, instructionID string) (*model.Instruction, error)
}

type instructionHandlers struct {
	instructions instructionsService
	auth         *servicesauth.Service
	log          *slog.Logger
}

// createInstructionReq 是下指令的请求体：正文的业务规则（9000 字符上限）
// 由服务层校验，绑定层只要求必填（与认证接口同一分工）。
type createInstructionReq struct {
	Body string `json:"body" binding:"required"`
	// 送达时机（ADR-0008）：省略时默认"下一轮结束"；两者都 false 由
	// 服务层按 validation_failed 拒绝。
	OnStop   *bool `json:"on_stop"`
	OnPrompt *bool `json:"on_prompt"`
}

// list 处理 GET /sessions/{id}/instructions（api.md 第 8 节）：属主该会话
// 的指令列表，按创建顺序，排队、送达与失效的都在时间线里。
//
// @Summary     指令列表
// @Description 列出属主一个会话的全部指令：id、body、status、created_via、created_at、delivered_at、delivered_via。读路径顺带把超过有效期的排队指令登记为 expired。非属主的会话按 404（api.md 第 1、8 节）。
// @Tags        会话与指令
// @Produce     json
// @Security    BearerAuth
// @Param       id  path     string true "会话 ID"
// @Success     200 {object} httpx.Envelope{data=[]http.InstructionItem}
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     403 {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Failure     404 {object} httpx.Envelope "not_found：会话不存在，或不属于当前用户"
// @Router      /api/v1/sessions/{id}/instructions [get]
func (h *instructionHandlers) list(c *gin.Context) {
	rows, err := h.instructions.List(c.Request.Context(), userIDOf(c), c.Param("id"))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	items := make([]model.InstructionView, 0, len(rows))
	for _, row := range rows {
		items = append(items, model.InstructionViewOf(row))
	}
	httpx.OK(c, http.StatusOK, items)
}

// create 处理 POST /sessions/{id}/instructions（api.md 第 8 节）：入队并
// 返回指令对象，201。追问窗口内的立即送达随票 11 接入，本票只入队。
//
// @Summary     下指令
// @Description 给属主的一个会话下指令：正文最多 9000 个字符，入队后在下一个可送达的时机交给 Claude。201 返回指令对象。会话不存在或不属于当前用户按 404。
// @Description 票 11 起：会话在追问窗口内时立即送达（api.md 第 8 节）。
// @Tags        会话与指令
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       id   path     string                        true "会话 ID"
// @Param       body body     http.CreateInstructionRequest true "指令正文"
// @Success     201  {object} httpx.Envelope{data=http.InstructionItem}
// @Failure     400  {object} httpx.Envelope "validation_failed：正文为空或超过 9000 字符"
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     403  {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Failure     404  {object} httpx.Envelope "not_found：会话不存在，或不属于当前用户"
// @Router      /api/v1/sessions/{id}/instructions [post]
func (h *instructionHandlers) create(c *gin.Context) {
	var req createInstructionReq
	if !bindJSON(c, &req) {
		return
	}
	onStop, onPrompt := true, false
	if req.OnStop != nil {
		onStop = *req.OnStop
	}
	if req.OnPrompt != nil {
		onPrompt = *req.OnPrompt
	}
	if !requireStepUp(c, h.auth, h.log) {
		return
	}
	row, err := h.instructions.CreateWithDelivery(c.Request.Context(), userIDOf(c), c.Param("id"), req.Body, createdViaOf(), onStop, onPrompt)
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusCreated, model.InstructionViewOf(*row))
}

// revoke 处理 DELETE /instructions/{id}（api.md 第 8 节）：只对排队中的
// 指令有效，204；已不在排队的 409 conflict；不存在或非属主 404。
//
// @Summary     撤销指令
// @Description 撤销属主的一条排队指令，204。只对排队中的指令有效：已送达、已撤销或已过期的返回 409 conflict。目标不存在或不属于当前用户按 404（api.md 第 1、8 节）。
// @Tags        会话与指令
// @Security    BearerAuth
// @Param       id  path     string true "指令 ID"
// @Success     204 {object} httpx.Envelope
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     403 {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Failure     404 {object} httpx.Envelope "not_found：指令不存在，或不属于当前用户"
// @Failure     409 {object} httpx.Envelope "conflict：指令已不在排队"
// @Router      /api/v1/instructions/{id} [delete]
func (h *instructionHandlers) revoke(c *gin.Context) {
	_, err := h.instructions.Cancel(c.Request.Context(), userIDOf(c), c.Param("id"))
	if err != nil {
		if errors.Is(err, instructions.ErrNotCancellable) {
			httpx.Error(c, http.StatusConflict, model.CodeConflict, "只有排队中的指令可以撤销")
			return
		}
		writeServiceError(c, h.log, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// createdViaOf 记录指令来源。网页与 API 客户端共用同一个接口、用同一种
// 凭证，契约里没有渠道信号——v1 一律记 web（与决策的 via 同一处理）；
// 如果以后的客户端契约给出区分方式，从这里换成真实的判定。
func createdViaOf() string {
	return model.InstructionViaWeb
}
