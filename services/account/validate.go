package account

import (
	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// normalizeAndValidateEmail 归一化并校验邮箱；不合法返回 validation_failed。
func normalizeAndValidateEmail(email string) (string, error) {
	email = model.NormalizeEmail(email)
	if issues := model.ValidateEmail(email); len(issues) > 0 {
		return "", services.ValidationError(issues)
	}
	return email, nil
}

// validatePassword 校验口令规则（长度与“不与邮箱相同”）。
func validatePassword(password, email string) error {
	if issues := model.ValidatePassword(password, email); len(issues) > 0 {
		return services.ValidationError(issues)
	}
	return nil
}

// hashPassword 计算口令散列；散列器错误（拿不到随机数等）按内部错误上抛。
func (s *Service) hashPassword(password string) (string, error) {
	hash, err := s.hasher.Hash(password)
	if err != nil {
		return "", services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
	return hash, nil
}
