// 设置接口（api.md 第 10 节）：读取与部分更新当前用户的设置。全部要求
// 登录；取值范围的校验在服务层，非法值 400 validation_failed 带字段明细。
package http

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/pkg/httpx"
	servicessettings "git.podcode.net/podcode/hermes/services/settings"
)

// registerSettingsRoutes 挂设置接口。
func registerSettingsRoutes(api gin.IRouter, deps Deps) {
	h := &settingsHandlers{settings: deps.Settings, log: deps.Log}
	g := api.Group("/settings", requestMeta(), requireAuth(deps), requireStepUpGate(deps))
	g.GET("", h.get)
	g.PATCH("", h.patch)
}

type settingsHandlers struct {
	settings *servicessettings.Service
	log      *slog.Logger
}

// get 处理 GET /settings（api.md 第 10 节）。
//
// @Summary     用户设置
// @Description 返回当前用户的设置：邮件渠道开关（notify_email；notify_push 是遗留字段，推送已改为按设备订阅——ADR-0012，不再参与判定）与每渠道每小时通知上限（notify_hourly_cap）、等待参数（grace_seconds、wait_seconds、followup_seconds、instruction_ttl_hours）、超时拒绝、语言（api.md 第 10 节）。presence_seconds 已随 ADR-0007 移除，不再返回。
// @Tags        设置
// @Produce     json
// @Security    BearerAuth
// @Success     200 {object} httpx.Envelope{data=http.SettingsPayload}
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     403 {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Router      /api/v1/settings [get]
func (h *settingsHandlers) get(c *gin.Context) {
	row, err := h.settings.Get(c.Request.Context(), userIDOf(c))
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, settingsPayload(*row))
}

// patchSettingsReq 是部分更新的请求体：指针字段区分“没给”与“零值”
// （api.md 第 10 节“设置的部分字段”）。绑定层不设 required；范围校验在
// 服务层，把全部非法字段一次报全。
type patchSettingsReq struct {
	NotifyEmail     *bool `json:"notify_email"`
	NotifyPush      *bool `json:"notify_push"`
	NotifyHourlyCap *int  `json:"notify_hourly_cap"`
	GraceSeconds    *int  `json:"grace_seconds"`
	WaitSeconds     *int  `json:"wait_seconds"`
	// PresenceSeconds 已移除：保留字段只为识别旧客户端并回 400。
	PresenceSeconds     *int    `json:"presence_seconds"`
	FollowupSeconds     *int    `json:"followup_seconds"`
	DenyOnTimeout       *bool   `json:"deny_on_timeout"`
	DenyMessage         *string `json:"deny_message"`
	InstructionTTLHours *int    `json:"instruction_ttl_hours"`
	Locale              *string `json:"locale"`
	// 通知策略（票 P2-03）：静默时段与静音来源。
	QuietStart          *string   `json:"quiet_start"`
	QuietEnd            *string   `json:"quiet_end"`
	QuietTZ             *string   `json:"quiet_tz"`
	MutedTokenIDs       *[]string `json:"muted_token_ids"`
	NearTimeoutReminder *bool     `json:"near_timeout_reminder"`
	// 快捷文案模板（票 P2-04）：整组替换，空数组表示清空。
	RejectTemplates      *[]string `json:"reject_templates"`
	InstructionTemplates *[]string `json:"instruction_templates"`
	// 一轮结束提醒的在场阈值（票 14）：0 = 每轮都提醒。
	TurnNoticeIdleMinutes *int `json:"turn_notice_idle_minutes"`
}

// patch 处理 PATCH /settings：返回更新后的设置。
//
// @Summary     更新用户设置
// @Description 部分更新当前用户的设置，返回更新后的完整设置。逐项校验取值范围：notify_hourly_cap 10-200、grace_seconds 0-120、wait_seconds 10-540、followup_seconds 0-300、instruction_ttl_hours 1-720、deny_message 最多 500 字符、locale zh-CN 或 en-US、turn_notice_idle_minutes 0-1440（票 14：一轮结束提醒的在场阈值，0 = 每轮都提醒）。presence_seconds 已随 ADR-0007 移除，传入即返回 400 validation_failed。非法值 400 validation_failed，details 列出字段。
// @Tags        设置
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       body body     http.PatchSettingsRequest true "要更新的字段，至少一个"
// @Success     200  {object} httpx.Envelope{data=http.SettingsPayload}
// @Failure     400  {object} httpx.Envelope "validation_failed：取值超出范围或没有任何字段"
// @Failure     401  {object} httpx.Envelope "unauthorized"
// @Failure     403  {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Router      /api/v1/settings [patch]
func (h *settingsHandlers) patch(c *gin.Context) {
	var req patchSettingsReq
	if !bindJSON(c, &req) {
		return
	}
	row, err := h.settings.Update(c.Request.Context(), userIDOf(c), servicessettings.UpdateInput{
		NotifyEmail:           req.NotifyEmail,
		NotifyPush:            req.NotifyPush,
		NotifyHourlyCap:       req.NotifyHourlyCap,
		GraceSeconds:          req.GraceSeconds,
		WaitSeconds:           req.WaitSeconds,
		PresenceSeconds:       req.PresenceSeconds,
		FollowupSeconds:       req.FollowupSeconds,
		DenyOnTimeout:         req.DenyOnTimeout,
		DenyMessage:           req.DenyMessage,
		InstructionTTLHours:   req.InstructionTTLHours,
		Locale:                req.Locale,
		QuietStart:            req.QuietStart,
		QuietEnd:              req.QuietEnd,
		QuietTZ:               req.QuietTZ,
		MutedTokenIDs:         req.MutedTokenIDs,
		NearTimeoutReminder:   req.NearTimeoutReminder,
		RejectTemplates:       req.RejectTemplates,
		InstructionTemplates:  req.InstructionTemplates,
		TurnNoticeIdleMinutes: req.TurnNoticeIdleMinutes,
	})
	if err != nil {
		writeServiceError(c, h.log, err)
		return
	}
	httpx.OK(c, http.StatusOK, settingsPayload(*row))
}
