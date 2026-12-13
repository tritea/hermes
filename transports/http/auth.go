package http

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	servicesaccount "git.podcode.net/podcode/hermes/services/account"
	servicesauth "git.podcode.net/podcode/hermes/services/auth"
)

// 请求体结构。业务规则（邮箱格式、口令长度）由 services/model 校验，
// 绑定层只要求必填，避免两处规则漂移。
type registerReq struct {
	Email    string `json:"email" binding:"required"`
	Password string `json:"password" binding:"required"`
}

type loginReq struct {
	Email    string `json:"email" binding:"required"`
	Password string `json:"password" binding:"required"`
}

type emailOnlyReq struct {
	Email string `json:"email" binding:"required"`
}

type verifyReq struct {
	Email string `json:"email" binding:"required"`
	Code  string `json:"code" binding:"required"`
}

// verifyRegionReq 是异地登录验证（票 25）的请求体：登录回应里的挑战令牌
// 与邮箱验证码。
type verifyRegionReq struct {
	ChallengeToken string `json:"challenge_token" binding:"required"`
	Code           string `json:"code" binding:"required"`
}

// resendRegionReq 是异地登录验证码重发的请求体：只带挑战令牌。
type resendRegionReq struct {
	ChallengeToken string `json:"challenge_token" binding:"required"`
}

// refreshTokenReq 是续期与退出的请求体：一个 refresh token。
type refreshTokenReq struct {
	RefreshToken string `json:"refresh_token" binding:"required"`
}

type resetPasswordReq struct {
	Token       string `json:"token" binding:"required"`
	NewPassword string `json:"new_password" binding:"required"`
}

// registerAuthRoutes 挂认证接口（api.md 第 5 节的匿名端点）。
func registerAuthRoutes(api gin.IRouter, deps Deps) {
	h := &authHandlers{account: deps.Account, auth: deps.Auth, log: deps.Log}
	api.POST("/auth/register", h.register)
	api.POST("/auth/resend-code", h.resendCode)
	api.POST("/auth/verify-email", h.verifyEmail)
	api.POST("/auth/login", h.login)
	// 异地登录验证（票 25）：登录返回 403 region_verification_required 后，
	// 这两个匿名端点用挑战令牌完成验证/重发。
	api.POST("/auth/verify-region", h.verifyRegion)
	api.POST("/auth/resend-region-code", h.resendRegionCode)
	api.POST("/auth/forgot-password", h.forgotPassword)
	api.POST("/auth/refresh", h.refresh)
	api.POST("/auth/logout", h.logout)
	api.POST("/auth/reset-password", h.resetPassword)
}

type authHandlers struct {
	account *servicesaccount.Service
	auth    *servicesauth.Service
	log     *slog.Logger
}

// register 注册一个用户。
//
// @Summary     注册用户
// @Description 提交邮箱与口令，发一封带验证码的邮件。无论邮箱是否存在，回应都一样（api.md 第 5 节），不能被用来探测邮箱。
// @Tags        认证
// @Accept      json
// @Produce     json
// @Param       body body     http.RegisterRequest true "邮箱与口令（口令 8 到 128 个字符，不能与邮箱相同）"
// @Success     202  {object} httpx.Envelope{data=http.EmptyResponse}
// @Failure     400  {object} httpx.Envelope "validation_failed：参数不合法"
// @Failure     403  {object} httpx.Envelope "registration_closed：注册当前没有开放"
// @Failure     429  {object} httpx.Envelope "rate_limited：每个地址每小时 5 次"
// @Router      /api/v1/auth/register [post]
func (h *authHandlers) register(c *gin.Context) {
	var req registerReq
	if !bindJSON(c, &req) {
		return
	}
	err := h.account.Register(c.Request.Context(), servicesaccount.RegisterInput{
		Email:    req.Email,
		Password: req.Password,
	})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusAccepted, struct{}{})
}

// resendCode 重发验证码。
//
// @Summary     重发验证码
// @Description 给未验证的邮箱重发一封验证码邮件。恒定 202，不区分邮箱是否存在。两次重发间隔 60 秒、每天最多 5 次。
// @Tags        认证
// @Accept      json
// @Produce     json
// @Param       body body     http.EmailRequest true "邮箱"
// @Success     202  {object} httpx.Envelope{data=http.EmptyResponse}
// @Failure     400  {object} httpx.Envelope "validation_failed"
// @Failure     429  {object} httpx.Envelope "rate_limited：60 秒间隔或每天 5 次"
// @Router      /api/v1/auth/resend-code [post]
func (h *authHandlers) resendCode(c *gin.Context) {
	var req emailOnlyReq
	if !bindJSON(c, &req) {
		return
	}
	err := h.account.ResendCode(c.Request.Context(), servicesaccount.ResendInput{
		Email: req.Email,
	})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusAccepted, struct{}{})
}

// verifyEmail 校验验证码并直接登录。
//
// @Summary     验证邮箱并直接登录
// @Description 提交邮箱与验证码，验证通过后激活用户并直接签发一对令牌（api.md 第 5 节）。回应不带 expires_in。
// @Tags        认证
// @Accept      json
// @Produce     json
// @Param       body body     http.VerifyEmailRequest true "邮箱与 6 位验证码"
// @Success     200  {object} httpx.Envelope{data=http.VerifyEmailResponse}
// @Failure     400  {object} httpx.Envelope "validation_failed：验证码不正确、已过期或尝试超限"
// @Failure     401  {object} httpx.Envelope "account_disabled：账号已被停用"
// @Failure     409  {object} httpx.Envelope "conflict：账号已激活，请直接登录"
// @Router      /api/v1/auth/verify-email [post]
func (h *authHandlers) verifyEmail(c *gin.Context) {
	var req verifyReq
	if !bindJSON(c, &req) {
		return
	}
	issued, err := h.account.VerifyEmail(c.Request.Context(), servicesaccount.VerifyInput{
		Email: req.Email,
		Code:  req.Code,
	})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, issuedPayload(issued, false))
}

// login 用口令登录。
//
// @Summary     登录
// @Description 校验邮箱与口令，签发一对令牌。近 30 天没有相同浏览器标识的登录时，发新设备提醒邮件（api.md 第 5 节）。
// @Tags        认证
// @Accept      json
// @Produce     json
// @Param       body body     http.RegisterRequest true "邮箱与口令"
// @Success     200  {object} httpx.Envelope{data=http.LoginResponse}
// @Failure     400  {object} httpx.Envelope "validation_failed"
// @Failure     401  {object} httpx.Envelope "invalid_credentials：邮箱或密码不正确；email_not_verified：邮箱尚未验证；account_disabled：账号已被停用"
// @Failure     403  {object} httpx.Envelope "region_verification_required：异地登录，meta 带 challenge_token/from_region/to_region/cooldown_seconds/expires_in"
// @Failure     429  {object} httpx.Envelope "rate_limited / region_locked：meta.retry_after 给出秒数"
// @Router      /api/v1/auth/login [post]
func (h *authHandlers) login(c *gin.Context) {
	var req loginReq
	if !bindJSON(c, &req) {
		return
	}
	issued, err := h.auth.Login(c.Request.Context(), servicesauth.LoginInput{
		Email:    req.Email,
		Password: req.Password,
	})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, issuedPayload(issued, true))
}

// verifyRegion 用邮箱验证码确认异地登录。
//
// @Summary     确认异地登录
// @Description 提交登录回应里的挑战令牌与 6 位邮箱验证码。通过后签发一对令牌、把可信地区替换为新地区，并让该账号在其他设备上的登录全部下线（新登录同时获得高危操作解锁态）。连续输错达到上限会锁定登录并返回 429 region_locked。
// @Tags        认证
// @Accept      json
// @Produce     json
// @Param       body body     http.VerifyRegionRequest true "挑战令牌与 6 位验证码"
// @Success     200  {object} httpx.Envelope{data=http.LoginResponse}
// @Failure     400  {object} httpx.Envelope "validation_failed：验证码不正确、已使用、已过期或挑战无效"
// @Failure     401  {object} httpx.Envelope "account_disabled：账号已被停用"
// @Failure     429  {object} httpx.Envelope "region_locked / rate_limited：meta.retry_after 给出秒数"
// @Router      /api/v1/auth/verify-region [post]
func (h *authHandlers) verifyRegion(c *gin.Context) {
	var req verifyRegionReq
	if !bindJSON(c, &req) {
		return
	}
	issued, err := h.auth.VerifyRegion(c.Request.Context(), req.ChallengeToken, req.Code)
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, issuedPayload(issued, true))
}

// resendRegionCode 重发异地登录验证码。
//
// @Summary     重发异地登录验证码
// @Description 用登录回应里的挑战令牌重发一封 6 位验证码。两次重发间隔 60 秒；锁定期间返回 429 region_locked。
// @Tags        认证
// @Accept      json
// @Produce     json
// @Param       body body     http.ResendRegionRequest true "挑战令牌"
// @Success     202  {object} httpx.Envelope{data=http.EmptyResponse}
// @Failure     400  {object} httpx.Envelope "validation_failed：挑战无效或已过期"
// @Failure     429  {object} httpx.Envelope "region_locked / rate_limited：meta.retry_after 给出秒数"
// @Router      /api/v1/auth/resend-region-code [post]
func (h *authHandlers) resendRegionCode(c *gin.Context) {
	var req resendRegionReq
	if !bindJSON(c, &req) {
		return
	}
	if err := h.auth.ResendRegionCode(c.Request.Context(), req.ChallengeToken); err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusAccepted, struct{}{})
}

// issuedPayload 拼 login/refresh/verify-email 的发行回应。verify-email 不带
// expires_in（api.md 第 5 节），login 与 refresh 带。
func issuedPayload(issued model.IssuedLogin, withExpiresIn bool) gin.H {
	payload := gin.H{
		"access_token":  issued.AccessToken,
		"refresh_token": issued.RefreshToken,
		"user":          userPayload(issued.User, issued.Settings),
	}
	if withExpiresIn {
		payload["expires_in"] = issued.ExpiresIn
	}
	return payload
}

// refresh 用 refresh token 续期。
//
// @Summary     续期
// @Description 换发新的 Access Token 与 refresh token，旧的 refresh token 作废（system-design 3.7）。被重放的旧 refresh token 会吊销整个登录族并发邮件提醒。
// @Tags        认证
// @Accept      json
// @Produce     json
// @Param       body body     http.RefreshRequest true "refresh token"
// @Success     200  {object} httpx.Envelope{data=http.LoginResponse}
// @Failure     400  {object} httpx.Envelope "validation_failed"
// @Failure     401  {object} httpx.Envelope "unauthorized：凭证无效或已过期"
// @Router      /api/v1/auth/refresh [post]
func (h *authHandlers) refresh(c *gin.Context) {
	var req refreshTokenReq
	if !bindJSON(c, &req) {
		return
	}
	issued, err := h.auth.Refresh(c.Request.Context(), req.RefreshToken)
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, issuedPayload(issued, true))
}

// logout 吊销 refresh token 指向的那一条登录。
//
// @Summary     退出登录
// @Description 吊销这一个登录，204 无正文。
// @Tags        认证
// @Accept      json
// @Param       body body     http.RefreshRequest true "refresh token"
// @Success     204  {object} httpx.Envelope
// @Failure     400  {object} httpx.Envelope "validation_failed"
// @Router      /api/v1/auth/logout [post]
func (h *authHandlers) logout(c *gin.Context) {
	var req refreshTokenReq
	if !bindJSON(c, &req) {
		return
	}
	if err := h.auth.Logout(c.Request.Context(), req.RefreshToken); err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// resetPassword 用重置令牌设置新口令。
//
// @Summary     重置口令
// @Description 提交重置链接里的一次性令牌与新口令，全部登录下线（api.md 第 5 节）。
// @Tags        认证
// @Accept      json
// @Param       body body     http.ResetPasswordRequest true "重置令牌与新口令"
// @Success     204  {object} httpx.Envelope
// @Failure     400  {object} httpx.Envelope "validation_failed：令牌无效、已过期或口令不合法"
// @Router      /api/v1/auth/reset-password [post]
func (h *authHandlers) resetPassword(c *gin.Context) {
	var req resetPasswordReq
	if !bindJSON(c, &req) {
		return
	}
	err := h.account.ResetPassword(c.Request.Context(), servicesaccount.ResetInput{
		Token:       req.Token,
		NewPassword: req.NewPassword,
	})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// forgotPassword 申请找回密码。
//
// @Summary     申请找回密码
// @Description 给邮箱发一封带重置链接的邮件，链接 30 分钟有效、一次性。无论邮箱是否存在，回应都一样（api.md 第 5 节）。
// @Tags        认证
// @Accept      json
// @Produce     json
// @Param       body body     http.EmailRequest true "邮箱"
// @Success     202  {object} httpx.Envelope{data=http.EmptyResponse}
// @Failure     400  {object} httpx.Envelope "validation_failed"
// @Failure     429  {object} httpx.Envelope "rate_limited：每个地址每小时 5 次、每个邮箱每小时 3 次"
// @Router      /api/v1/auth/forgot-password [post]
func (h *authHandlers) forgotPassword(c *gin.Context) {
	var req emailOnlyReq
	if !bindJSON(c, &req) {
		return
	}
	err := h.account.ForgotPassword(c.Request.Context(), servicesaccount.ForgotInput{
		Email: req.Email,
	})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusAccepted, struct{}{})
}
