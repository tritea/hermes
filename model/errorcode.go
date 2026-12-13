package model

// API 错误码的封闭词汇（api.md 第 2 节）。code 是稳定的机器可读值，
// message 是给人看的说明，随界面语言变化。
const (
	CodeValidationFailed   = "validation_failed"
	CodeUnauthorized       = "unauthorized"
	CodeEmailNotVerified   = "email_not_verified"
	CodeAccountDisabled    = "account_disabled"
	CodeInvalidCredentials = "invalid_credentials"
	CodeForbidden          = "forbidden"
	CodeRegistrationClosed = "registration_closed"
	CodeInvalidSetupCode   = "invalid_setup_code"
	CodeAlreadyInitialized = "already_initialized"
	CodeNotFound           = "not_found"
	CodeRequestNotPending  = "request_not_pending"
	CodeConflict           = "conflict"
	CodePayloadTooLarge    = "payload_too_large"
	CodeRateLimited        = "rate_limited"
	CodeAgentOffline       = "agent_offline"
	// 高危操作邮箱二次验证（票 26）：未解锁时 403，账号被锁定时 429。
	CodeStepUpRequired = "step_up_required"
	CodeStepUpLocked   = "step_up_locked"
	// 异地登录地区守卫（票 25）：异地登录未验证时 403，账号被锁定时 429。
	CodeRegionVerificationRequired = "region_verification_required"
	CodeRegionLocked               = "region_locked"
	CodeInternal                   = "internal"
)
