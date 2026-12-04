package http

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/go-playground/validator/v10"

	"git.podcode.net/podcode/hermes/pkg/httpx"
)

// bindJSON 绑定并校验 JSON 请求体，失败时按 api.md 第 2 节写出错误并返回 false：
// 体积超限回 413 payload_too_large；字段校验失败回 400 validation_failed 并把
// validator 的每个问题映射成 details；其余（JSON 语法坏等）回 400。
func bindJSON(c *gin.Context, dst any) bool {
	if err := c.ShouldBindJSON(dst); err != nil {
		writeBindError(c, err)
		return false
	}
	return true
}

// writeBindError 把绑定错误翻译成包络回应。
func writeBindError(c *gin.Context, err error) {
	switch {
	case isBodyTooLarge(err):
		httpx.Error(c, http.StatusRequestEntityTooLarge, "payload_too_large", "请求体过大")
	case errors.As(err, new(validator.ValidationErrors)):
		details := make([]httpx.FieldError, 0, 4)
		for _, fe := range err.(validator.ValidationErrors) {
			details = append(details, httpx.FieldError{Field: fe.Field(), Rule: fe.Tag()})
		}
		httpx.ErrorWithDetails(c, http.StatusBadRequest, "validation_failed", "请求参数不合法", details)
	default:
		httpx.Error(c, http.StatusBadRequest, "validation_failed", "请求体无法解析为合法 JSON")
	}
}
