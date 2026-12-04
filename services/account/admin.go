package account

import (
	"context"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// CreateVerifiedUser 由管理命令行创建直接可用的用户：已验证、active、
// 可带 admin 角色（api.md 第 11 节：hermes admin user add）。
// 管理员不能替普通用户走日常路径，这条命令只用于引导第一个用户。
// （启停随票 14 迁到 services/admin：与 HTTP 管理接口同一份业务规则。）
func (s *Service) CreateVerifiedUser(ctx context.Context, email, password, role string) (*model.User, error) {
	email, err := normalizeAndValidateEmail(email)
	if err != nil {
		return nil, err
	}
	if err := validatePassword(password, email); err != nil {
		return nil, err
	}
	if !model.IsValidUserRole(role) {
		return nil, services.ValidationError([]model.FieldIssue{{Field: "role", Rule: "oneof"}})
	}
	exists, err := s.users.EmailExists(ctx, email)
	if err != nil {
		return nil, fmt.Errorf("failed to check email existence: %w", err)
	}
	if exists {
		return nil, services.NewError(409, model.CodeConflict, "该邮箱已被占用")
	}
	passwordHash, err := s.hashPassword(password)
	if err != nil {
		return nil, err
	}
	now := s.nowAt()
	user := &model.User{
		ID:              newID(),
		Email:           email,
		PasswordHash:    passwordHash,
		Role:            role,
		Status:          model.UserStatusActive,
		EmailVerifiedAt: &now,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	err = s.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.users.CreateUser(ctx, user); err != nil {
			return err
		}
		return s.users.CreateSettings(ctx, defaultSettings(user.ID, now))
	})
	if err != nil {
		return nil, err
	}
	return user, nil
}

// SetUserStatus 已随票 14 迁到 services/admin（与 HTTP 管理接口同一份
// 业务规则：不能停用自己/最后一位 active 管理员，停用级联收走登录、
// Token 与挂起调用）。命令行走 services/admin.SetUserStatus。

// ListUsers 列出全部用户，供管理命令行查看。
func (s *Service) ListUsers(ctx context.Context) ([]model.User, error) {
	return s.users.ListUsers(ctx)
}
