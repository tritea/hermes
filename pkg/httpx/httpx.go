// Package httpx 提供 HTTP 响应包络与错误写出。
// 包络形态与错误码取值见 docs/plan/api.md 第 1、2 节：
// error 是 {code, message} 对象而不是字符串，这是有意与通用规则不同（ADR-0006）。
package httpx

import (
	"github.com/gin-gonic/gin"
)

// ErrorBody 是机器可读的稳定错误码加给人看的说明。validation_failed
// 在 details 里列出字段问题（api.md 第 2 节）。
type ErrorBody struct {
	Code    string       `json:"code"`
	Message string       `json:"message"`
	Details []FieldError `json:"details,omitempty"`
}

// FieldError 是一条字段级校验问题，形态与 model.FieldIssue 对齐。
type FieldError struct {
	Field string `json:"field"`
	Rule  string `json:"rule"`
}

// Meta 是分页或重试提示等附加信息，没有时为 null。
type Meta map[string]any

// Envelope 是所有 /api/v1 响应的统一外壳。
type Envelope struct {
	Success bool       `json:"success"`
	Data    any        `json:"data"`
	Error   *ErrorBody `json:"error"`
	Meta    *Meta      `json:"meta"`
}

// OK 以包络形式写出成功响应。
func OK(c *gin.Context, status int, data any) {
	c.JSON(status, Envelope{Success: true, Data: data})
}

// OKWithMeta 以包络形式写出带 meta 的成功响应（分页、retry_after）。
func OKWithMeta(c *gin.Context, status int, data any, meta Meta) {
	c.JSON(status, Envelope{Success: true, Data: data, Meta: &meta})
}

// Error 以包络形式写出错误响应。message 是给用户的中英文说明；
// 500 的 internal 错误不得携带内部细节，由调用方负责。
func Error(c *gin.Context, status int, code, message string) {
	c.JSON(status, Envelope{
		Success: false,
		Error:   &ErrorBody{Code: code, Message: message},
	})
}

// ErrorWithMeta 以包络形式写出带 meta 的错误响应（如 rate_limited 的 retry_after）。
func ErrorWithMeta(c *gin.Context, status int, code, message string, meta Meta) {
	c.JSON(status, Envelope{
		Success: false,
		Error:   &ErrorBody{Code: code, Message: message},
		Meta:    &meta,
	})
}

// ErrorWithDetails 以包络形式写出带 details 的校验错误。
func ErrorWithDetails(c *gin.Context, status int, code, message string, details []FieldError) {
	c.JSON(status, Envelope{
		Success: false,
		Error:   &ErrorBody{Code: code, Message: message, Details: details},
	})
}

// AbortError 写出错误并中止后续处理器的执行，供中间件使用。
func AbortError(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, Envelope{
		Success: false,
		Error:   &ErrorBody{Code: code, Message: message},
	})
}
