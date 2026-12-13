package services

import (
	"fmt"
	"time"

	"git.podcode.net/podcode/hermes/model"
)

// Error 是业务层返回给接口层的错误：状态码、稳定错误码与给人看的说明。
// 接口层按它的字段写出 api.md 第 2 节的包络，未知错误一律 500 internal。
type Error struct {
	Status     int
	Code       string
	Message    string
	RetryAfter time.Duration      // 大于 0 时接口层写 meta.retry_after
	Details    []model.FieldIssue // validation_failed 的字段明细
	// Meta 是错误响应附带的额外 meta（票 25 的异地登录挑战：challenge_token、
	// from_region、to_region 等）。键都是稳定的机器可读值；RetryAfter 大于
	// 0 时接口层会合并写 retry_after。
	Meta map[string]any
}

// Error 实现 error 接口：日志与命令行看到的是“码：说明”。
func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// NewError 构造一个带稳定错误码的业务错误。
func NewError(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

// ValidationError 构造 400 validation_failed，明细列出不合法的字段。
func ValidationError(details []model.FieldIssue) *Error {
	return &Error{
		Status:  400,
		Code:    model.CodeValidationFailed,
		Message: "请求参数不合法",
		Details: details,
	}
}

// RateLimited 构造 429 rate_limited，retryAfter 折算成 meta.retry_after 的秒数。
func RateLimited(retryAfter time.Duration) *Error {
	return &Error{
		Status:     429,
		Code:       model.CodeRateLimited,
		Message:    "操作过于频繁，请稍后再试",
		RetryAfter: retryAfter,
	}
}

// RetryAfterSeconds 返回给 meta.retry_after 用的整秒数（向上取整）。
func (e *Error) RetryAfterSeconds() int64 {
	if e.RetryAfter <= 0 {
		return 0
	}
	return int64((e.RetryAfter + time.Second - 1) / time.Second)
}
