package setup

import (
	"context"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/services"
)

// SetupInput 是 POST /setup 的请求（api.md 第 13 节）。
type SetupInput struct {
	Code             string
	Email            string
	Password         string
	RegistrationMode string
	SMTP             *mail.SMTPConfig // nil 表示不改 SMTP
}

// Setup 完成首次初始化（api.md 第 13 节 POST /setup）：
//   - 已初始化返回 409 already_initialized；
//   - 同一客户端地址每分钟最多 10 次尝试，超出 429 rate_limited；
//   - 初始化码错误返回 403 invalid_setup_code（常数时间比较）；
//   - 注册方式与 SMTP 取值不合法返回 400 validation_failed；
//   - 成功创建已验证的 admin 用户、写入注册方式、持久化 SMTP 覆盖、
//     作废初始化码，并签发一对令牌（与登录同一发行路径）。
func (s *Service) Setup(ctx context.Context, in SetupInput) (model.IssuedLogin, error) {
	initialized, err := s.Initialized(ctx)
	if err != nil {
		return model.IssuedLogin{}, err
	}
	if initialized {
		return model.IssuedLogin{}, services.NewError(409, model.CodeAlreadyInitialized,
			"服务已完成初始化，初始化接口不再可用")
	}
	if ok, after := s.attempts.Allow("setup:ip:" + contextx.IP(ctx)); !ok {
		return model.IssuedLogin{}, services.RateLimited(after)
	}
	if !s.codeMatches(in.Code) {
		return model.IssuedLogin{}, services.NewError(403, model.CodeInvalidSetupCode,
			"初始化码不正确")
	}
	if !model.IsSettableRegistrationMode(in.RegistrationMode) {
		return model.IssuedLogin{}, services.ValidationError(
			[]model.FieldIssue{{Field: "registration_mode", Rule: "oneof"}})
	}
	if in.SMTP != nil {
		if issues := validateSMTP(*in.SMTP); len(issues) > 0 {
			return model.IssuedLogin{}, services.ValidationError(issues)
		}
	}
	// 用户创建复用账户域的同一条业务路径（邮箱/口令校验、散列、
	// 默认设置、已验证状态）；管理员角色只在这里与命令行使用。
	user, err := s.account.CreateVerifiedUser(ctx, in.Email, in.Password, model.UserRoleAdmin)
	if err != nil {
		return model.IssuedLogin{}, err
	}
	now := s.clock.Now()
	if err := s.settings.UpsertSystemSetting(ctx, &model.SystemSetting{
		Key:       model.SystemSettingKeyRegistrationMode,
		Value:     map[string]any{"mode": in.RegistrationMode},
		UpdatedAt: now,
		UpdatedBy: user.ID,
		CreatedAt: now,
	}); err != nil {
		return model.IssuedLogin{}, err
	}
	if in.SMTP != nil {
		value, err := mail.SMTPOverrideToSetting(*in.SMTP, s.codec)
		if err != nil {
			return model.IssuedLogin{}, err
		}
		if err := s.settings.UpsertSystemSetting(ctx, &model.SystemSetting{
			Key:       model.SystemSettingKeySMTP,
			Value:     value,
			UpdatedAt: now,
			UpdatedBy: user.ID,
			CreatedAt: now,
		}); err != nil {
			return model.IssuedLogin{}, err
		}
	}
	// 用户已落库，初始化实际完成：码立即作废（Code 也会因 initialized 返回空）。
	s.invalidate()
	return s.issuer.IssueLogin(ctx, user)
}

// validateSMTP 校验初始化表单里的 SMTP 覆盖：只校验给了值的字段，
// 缺项回退配置；0 端口表示不覆盖端口。
func validateSMTP(cfg mail.SMTPConfig) []model.FieldIssue {
	var issues []model.FieldIssue
	if cfg.Port != 0 && (cfg.Port < 1 || cfg.Port > 65535) {
		issues = append(issues, model.FieldIssue{Field: "smtp.port", Rule: "range"})
	}
	switch cfg.Encryption {
	case "", "starttls", "smtps", "none":
	default:
		issues = append(issues, model.FieldIssue{Field: "smtp.encryption", Rule: "oneof"})
	}
	return issues
}
