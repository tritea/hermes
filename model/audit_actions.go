package model

// 审计动作的封闭词汇（system-design 第 4 节“审计动作”）。
// 新增动作必须同时更新 system-design 的表。
const (
	AuditUserRegister                 = "user.register"
	AuditUserVerifyEmail              = "user.verify_email"
	AuditUserDisabled                 = "user.disabled"
	AuditUserEnabled                  = "user.enabled"
	AuditAuthLogin                    = "auth.login"
	AuditAuthLoginFailed              = "auth.login_failed"
	AuditAuthLogout                   = "auth.logout"
	AuditAuthSessionRevoked           = "auth.session_revoked"
	AuditAuthPasswordChanged          = "auth.password_changed"
	AuditAuthPasswordResetRequested   = "auth.password_reset_requested"
	AuditAuthPasswordReset            = "auth.password_reset"
	AuditAuthRefreshReuse             = "auth.refresh_reuse"
	AuditTokenCreated                 = "token.created"
	AuditTokenRevoked                 = "token.revoked"
	AuditRequestDecided               = "request.decided"
	AuditRequestTimedOut              = "request.timed_out"
	AuditInstructionCreated           = "instruction.created"
	AuditInstructionDelivered         = "instruction.delivered"
	AuditInstructionCancelled         = "instruction.cancelled"
	AuditSettingsUpdated              = "settings.updated"
	AuditAdminRegistrationModeChanged = "admin.registration_mode_changed"
	AuditAdminQuotaChanged            = "admin.quota_changed"
	AuditAdminResetEmailSent          = "admin.reset_email_sent"
	AuditNotificationSuppressed       = "notification.suppressed"
	// 高危操作邮箱二次验证（票 26）。
	AuditAuthStepUpRequested = "auth.step_up_requested"
	AuditAuthStepUpVerified  = "auth.step_up_verified"
	AuditAuthStepUpFailed    = "auth.step_up_failed"
	AuditAuthStepUpLocked    = "auth.step_up_locked"
	AuditAuthStepUpRelocked  = "auth.step_up_relocked"
	// 异地登录地区守卫（票 25）。
	AuditAuthRegionChallenge    = "auth.region_challenge"
	AuditAuthRegionVerified     = "auth.region_verified"
	AuditAuthRegionVerifyFailed = "auth.region_verify_failed"
	AuditAuthRegionLocked       = "auth.region_locked"
)

// 审计记录的 target_type 取值。v1 是用户与 API Token 两种：Token 动作
// 的目标是 Token 本身，操作者是属主。票 67 起另有 claude_session：服务器
// 侧的指令动作（instruction.created）目标是挂靠指令的会话行。
const (
	AuditTargetUser          = "user"
	AuditTargetAPIToken      = "api_token"
	AuditTargetClaudeSession = "claude_session"
)
