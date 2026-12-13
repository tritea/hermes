package account

import (
	"context"
	"fmt"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/services"
)

// Register 创建待验证用户并发验证码邮件。回应恒定的部分：
// 邮箱已存在时同样走成功路径，不发信也不改库，回应与新邮箱一致
// （api.md 第 5 节：不能用注册接口探测邮箱）。
// 发信失败不改变回应：用户行已建好，稍后可用重发接口取码；错误进日志。
func (s *Service) Register(ctx context.Context, in RegisterInput) error {
	email, err := normalizeAndValidateEmail(in.Email)
	if err != nil {
		return err
	}
	if err := validatePassword(in.Password, email); err != nil {
		return err
	}
	if ok, after := s.registerIP.Allow("register:ip:" + contextx.IP(ctx)); !ok {
		return services.RateLimited(after)
	}
	open, err := s.registrationOpen(ctx)
	if err != nil {
		return fmt.Errorf("failed to check registration gate: %w", err)
	}
	if !open {
		return services.NewError(403, model.CodeRegistrationClosed,
			"注册当前没有开放：请由管理员先创建用户")
	}
	exists, err := s.users.EmailExists(ctx, email)
	if err != nil {
		return fmt.Errorf("failed to check email existence: %w", err)
	}
	if exists {
		return nil // 恒定回应：与新注册一致，不发信、不写库
	}
	code, err := s.newCode()
	if err != nil {
		return err
	}
	now := s.nowAt()
	passwordHash, err := s.hashPassword(in.Password)
	if err != nil {
		return err
	}
	codeHash, err := s.hashPassword(code)
	if err != nil {
		return err
	}
	user := &model.User{
		ID:           newID(),
		Email:        email,
		PasswordHash: passwordHash,
		Role:         model.UserRoleUser,
		Status:       model.UserStatusPending,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	emailCode := &model.EmailCode{
		ID:        newID(),
		UserID:    user.ID,
		CodeHash:  codeHash,
		Purpose:   model.EmailCodePurposeVerifyEmail,
		ExpiresAt: now.Add(CodeTTL),
		CreatedAt: now,
	}
	err = s.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.users.CreateUser(ctx, user); err != nil {
			return err
		}
		if err := s.users.CreateSettings(ctx, defaultSettings(user.ID, now)); err != nil {
			return err
		}
		if err := s.users.CreateEmailCode(ctx, emailCode); err != nil {
			return err
		}
		return s.audit.Record(ctx, s.newAuditEntry(ctx, user.ID, model.AuditUserRegister, user.ID, nil))
	})
	if err != nil {
		return err
	}
	s.sendCodeMail(ctx, email, code)
	return nil
}

// registrationOpen 组合两道注册闸门（票 14）：注册开关（system_settings
// 的 registration_mode，services/admin 的闸门实现）与票 03 的引导规则
// （第一个用户出现之前保持关闭——没有用户就没有人能登录去开它）。
// 开关读失败按关闭兜底（失败即关：注册开关宁可多关不可多开）。
func (s *Service) registrationOpen(ctx context.Context) (bool, error) {
	open, err := s.users.HasAnyUser(ctx)
	if err != nil {
		return false, err
	}
	if !open {
		return false, nil // 引导规则：没有任何用户，注册保持关闭
	}
	if s.gate == nil {
		return true, nil // 没有开关的部署沿用票 03 的行为
	}
	open, err = s.gate.RegistrationOpen(ctx)
	if err != nil {
		return false, err
	}
	return open, nil
}

// defaultSettings 拼一份默认用户设置（system-design 1.3 的默认值）。
func defaultSettings(userID string, now time.Time) *model.UserSettings {
	return &model.UserSettings{
		UserID:              userID,
		NotifyEmail:         false,
		NotifyPush:          false,
		NotifyHourlyCap:     model.NotifyHourlyCapDefault,
		GraceSeconds:        15,
		WaitSeconds:         300,
		PresenceSeconds:     300,
		FollowupSeconds:     60,
		DenyOnTimeout:       false,
		DenyMessage:         "",
		InstructionTTLHours: 72,
		Locale:              "zh-CN",
		// 一轮结束提醒的在场阈值（票 14）：默认 10 分钟（0 = 每轮都提醒）。
		TurnNoticeIdleMinutes: model.TurnNoticeIdleMinutesDefault,
		UpdatedAt:             now,
		CreatedAt:             now,
	}
}

// newCode 生成 6 位数字验证码。
func (s *Service) newCode() (string, error) {
	code, err := crypto.NewNumericCode(6)
	if err != nil {
		return "", services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
	return code, nil
}

// sendCodeMail 渲染并发送验证码邮件。失败只进日志：回应保持恒定，
// 用户稍后可以重发；日志里不出现验证码明文。
func (s *Service) sendCodeMail(ctx context.Context, to, code string) {
	body, err := mail.RenderVerificationCode(code, CodeTTL, CodeMaxAttempts)
	if err != nil {
		s.log.Error("failed to render verification mail", "err", err)
		return
	}
	err = s.mail.Send(ctx, mail.Message{
		To:      to,
		Subject: mail.SubjectVerificationCode,
		Body:    body,
	})
	if err != nil {
		s.log.Error("failed to send verification mail", "to", to, "err", err)
	}
}
