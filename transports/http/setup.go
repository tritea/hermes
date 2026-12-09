// 首次初始化接口（api.md 第 13 节）：状态查询与一次性提交。
// 两个接口都是匿名的；初始化完成后提交接口恒回 409。
package http

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/pkg/httpx"
	"git.podcode.net/podcode/hermes/pkg/mail"
	servicessetup "git.podcode.net/podcode/hermes/services/setup"
)

// registerSetupRoutes 挂初始化接口（api.md 第 13 节）。
func registerSetupRoutes(api gin.IRouter, deps Deps) {
	h := &setupHandlers{setup: deps.Setup, log: deps.Log}
	api.GET("/setup/status", h.status)
	api.POST("/setup", h.submit)
}

type setupHandlers struct {
	setup *servicessetup.Service
	log   *slog.Logger
}

// setupSMTPReq 是提交里的 SMTP 覆盖：字段都可省略，缺项回退配置。
type setupSMTPReq struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	From       string `json:"from"`
	Encryption string `json:"encryption"`
}

// setupReq 是 POST /setup 的请求（api.md 第 13 节）。
type setupReq struct {
	Code             string        `json:"code" binding:"required"`
	Email            string        `json:"email" binding:"required"`
	Password         string        `json:"password" binding:"required"`
	RegistrationMode string        `json:"registration_mode" binding:"required"`
	SMTP             *setupSMTPReq `json:"smtp"`
}

// status 处理 GET /setup/status：未初始化时返回表单默认值（注册方式与
// 配置/覆盖合并后的 SMTP），已初始化时只返回 initialized=true。
//
// @Summary     初始化状态
// @Description 未初始化时返回初始化表单的默认值（api.md 第 13 节）：注册方式与生效的 SMTP（口令绝不回传）；已初始化时只返回 initialized=true。
// @Tags        初始化
// @Produce     json
// @Success     200 {object} httpx.Envelope{data=http.SetupStatusDoc}
// @Router      /api/v1/setup/status [get]
func (h *setupHandlers) status(c *gin.Context) {
	view, err := h.setup.Status(c.Request.Context())
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, view)
}

// submit 处理 POST /setup：凭初始化码创建首个已验证管理员，应用注册
// 方式与 SMTP 覆盖，作废初始化码并直接签发一对令牌。
//
// @Summary     完成首次初始化
// @Description 凭初始化码创建首个已验证管理员（api.md 第 13 节），按 registration_mode 写系统设置，若带 smtp 则持久化；成功后初始化码作废、接口永久关闭（后续请求 409）。同一地址每分钟最多 10 次尝试。
// @Tags        初始化
// @Accept      json
// @Produce     json
// @Param       body body     http.SetupRequestDoc true "初始化码、管理员邮箱与口令、注册方式、可选 SMTP"
// @Success     201  {object} httpx.Envelope{data=http.SetupResponseDoc}
// @Failure     400  {object} httpx.Envelope "validation_failed：邮箱、口令、注册方式或 SMTP 取值不合法"
// @Failure     403  {object} httpx.Envelope "invalid_setup_code：初始化码不正确"
// @Failure     409  {object} httpx.Envelope "already_initialized：服务已完成初始化"
// @Failure     429  {object} httpx.Envelope "rate_limited：每个地址每分钟 10 次"
// @Router      /api/v1/setup [post]
func (h *setupHandlers) submit(c *gin.Context) {
	var req setupReq
	if !bindJSON(c, &req) {
		return
	}
	in := servicessetup.SetupInput{
		Code:             req.Code,
		Email:            req.Email,
		Password:         req.Password,
		RegistrationMode: req.RegistrationMode,
	}
	if req.SMTP != nil {
		in.SMTP = &mail.SMTPConfig{
			Host:       req.SMTP.Host,
			Port:       req.SMTP.Port,
			Username:   req.SMTP.Username,
			Password:   req.SMTP.Password,
			From:       req.SMTP.From,
			Encryption: req.SMTP.Encryption,
		}
	}
	issued, err := h.setup.Setup(c.Request.Context(), in)
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	// 与登录同一发行路径；契约里的 data 只有三个字段（不带 expires_in）。
	httpx.OK(c, http.StatusCreated, issuedPayload(issued, false))
}
