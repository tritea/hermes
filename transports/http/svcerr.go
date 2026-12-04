package http

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	"git.podcode.net/podcode/hermes/services"
)

// writeServiceError 把业务错误写成包络回应；未知错误按 500 internal 处理，
// 内部细节只进日志不进回应（api.md 第 2 节）。
func writeServiceError(c *gin.Context, log *slog.Logger, err error) {
	var e *services.Error
	if !errors.As(err, &e) {
		log.Error("unhandled service error",
			"request_id", requestIDOf(c), "err", err)
		httpx.Error(c, http.StatusInternalServerError, model.CodeInternal,
			"服务暂不可用，请稍后再试")
		return
	}
	if e.Details != nil {
		httpx.ErrorWithDetails(c, e.Status, e.Code, e.Message, toFieldErrors(e.Details))
		return
	}
	if e.RetryAfter > 0 {
		httpx.ErrorWithMeta(c, e.Status, e.Code, e.Message,
			httpx.Meta{"retry_after": e.RetryAfterSeconds()})
		return
	}
	httpx.Error(c, e.Status, e.Code, e.Message)
}

// toFieldErrors 把业务层的字段问题映射成包络里的 details。
func toFieldErrors(issues []model.FieldIssue) []httpx.FieldError {
	out := make([]httpx.FieldError, 0, len(issues))
	for _, issue := range issues {
		out = append(out, httpx.FieldError{Field: issue.Field, Rule: issue.Rule})
	}
	return out
}

// userPayload 拼 api.md 第 5 节的用户视图：id、email、role、status、
// email_verified、created_at、settings。
func userPayload(u model.User, s model.UserSettings) gin.H {
	verified := u.EmailVerifiedAt != nil
	return gin.H{
		"id":             u.ID,
		"email":          u.Email,
		"role":           u.Role,
		"status":         u.Status,
		"email_verified": verified,
		"created_at":     u.CreatedAt.UTC().Format(time.RFC3339),
		"settings":       settingsPayload(s),
	}
}

// settingsPayload 拼设置视图。
func settingsPayload(s model.UserSettings) gin.H {
	return gin.H{
		"notify_email":          s.NotifyEmail,
		"notify_push":           s.NotifyPush,
		"grace_seconds":         s.GraceSeconds,
		"wait_seconds":          s.WaitSeconds,
		"presence_seconds":      s.PresenceSeconds,
		"followup_seconds":      s.FollowupSeconds,
		"deny_on_timeout":       s.DenyOnTimeout,
		"deny_message":          s.DenyMessage,
		"instruction_ttl_hours": s.InstructionTTLHours,
		"locale":                s.Locale,
	}
}
