// Package user 是用户账户域的数据访问（GORM）：用户、设置、邮箱验证码、
// 找回密码令牌与登录记录。仓储只提供带属主或业务键条件的方法，
// 不提供按主键直取的通用方法（ADR-0006）；接口定义在使用它的 services 包里。
package user

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
	"git.podcode.net/podcode/hermes/repository/codec"
)

// Store 是用户账户域的仓储实现。db 是默认连接；事务经由 context 传播
// （pkg/dbtx），本包不自己开启事务。codec 用于 user_settings 的两组
// 快捷文案模板（票 P2-04）；其余列不加密。
type Store struct {
	db    *gorm.DB
	codec *codec.Codec
}

// NewStore 返回仓储实现。db 由装配层传入。没有 codec 时仍可用于不涉及
// 加密模板列的流程（测试里的轻量装配）；读到非空模板密文会报错。
func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

// NewStoreWithCodec 返回带记录级加解密的仓储实现，生产装配走这一条：
// user_settings 的 reject_templates 与 instruction_templates 落库前加密。
func NewStoreWithCodec(db *gorm.DB, c *codec.Codec) *Store {
	return &Store{db: db, codec: c}
}

// CreateUser 插入一个用户。email 的唯一性由数据库约束保证，
// 重复创建返回 gorm.ErrDuplicatedKey 的包装错误。
func (s *Store) CreateUser(ctx context.Context, u *model.User) error {
	if err := dbtx.From(ctx, s.db).Create(u).Error; err != nil {
		return fmt.Errorf("failed to create user: %w", err)
	}
	return nil
}

// GetUserByEmail 按邮箱（唯一业务键）取用户；查不到返回 model.ErrNotFound。
// 登录与验证码流程发生在鉴权之前，这里按邮箱定位属主是入口而非越权点。
func (s *Store) GetUserByEmail(ctx context.Context, email string) (*model.User, error) {
	var u model.User
	err := dbtx.From(ctx, s.db).Where("email = ?", email).First(&u).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("用户 %s 不存在: %w", email, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get user by email: %w", err)
	}
	return &u, nil
}

// GetUserByID 按主键取用户。调用方都先经凭证校验定位了属主
// （access token 校验、改密码、找回密码令牌），这里不是裸主键的通用入口（ADR-0006）。
func (s *Store) GetUserByID(ctx context.Context, userID string) (*model.User, error) {
	var u model.User
	err := dbtx.From(ctx, s.db).Where("id = ?", userID).First(&u).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("用户 %s 不存在: %w", userID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get user by id: %w", err)
	}
	return &u, nil
}

// UpdateUserPasswordByID 落新口令散列并推进 updated_at。调用方先经
// 当前口令或一次性令牌校验身份，才允许改写凭证。
func (s *Store) UpdateUserPasswordByID(ctx context.Context, userID, passwordHash string, now time.Time) error {
	result := dbtx.From(ctx, s.db).Model(&model.User{}).
		Where("id = ?", userID).
		Updates(map[string]any{"password_hash": passwordHash, "updated_at": now})
	if err := result.Error; err != nil {
		return fmt.Errorf("failed to update user password: %w", err)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("用户 %s 不存在: %w", userID, model.ErrNotFound)
	}
	return nil
}

// EmailExists 报告邮箱是否已被占用。注册用它决定恒定回应，不区分存在与否的路径。
func (s *Store) EmailExists(ctx context.Context, email string) (bool, error) {
	var count int64
	if err := dbtx.From(ctx, s.db).Model(&model.User{}).Where("email = ?", email).Count(&count).Error; err != nil {
		return false, fmt.Errorf("failed to count users by email: %w", err)
	}
	return count > 0, nil
}

// HasAnyUser 报告库里是否已有任何用户。第一个用户出现之前网页注册保持关闭。
func (s *Store) HasAnyUser(ctx context.Context) (bool, error) {
	var count int64
	if err := dbtx.From(ctx, s.db).Model(&model.User{}).Count(&count).Error; err != nil {
		return false, fmt.Errorf("failed to count users: %w", err)
	}
	return count > 0, nil
}

// ListUsers 列出全部用户，按创建时间先后。管理命令行的用户列表用。
func (s *Store) ListUsers(ctx context.Context) ([]model.User, error) {
	var users []model.User
	if err := dbtx.From(ctx, s.db).Order("created_at ASC").Find(&users).Error; err != nil {
		return nil, fmt.Errorf("failed to list users: %w", err)
	}
	return users, nil
}

// SetUserStatusByID 把属主明确的状态更新落库：id 由上层流程从带属主条件的
// 读取里取得，不作为裸主键入口。
func (s *Store) SetUserStatusByID(ctx context.Context, userID, status string, now time.Time) error {
	result := dbtx.From(ctx, s.db).Model(&model.User{}).
		Where("id = ?", userID).
		Updates(map[string]any{"status": status, "updated_at": now})
	if err := result.Error; err != nil {
		return fmt.Errorf("failed to set user status: %w", err)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("用户 %s 不存在或状态未变: %w", userID, model.ErrNotFound)
	}
	return nil
}

// ActivateUserByID 把待验证用户激活：带状态条件的更新，只对 pending 生效。
// 条件未命中说明并发下状态已变（已激活或被停用），返回 model.ErrConflict。
func (s *Store) ActivateUserByID(ctx context.Context, userID string, now time.Time) error {
	result := dbtx.From(ctx, s.db).Model(&model.User{}).
		Where("id = ? AND status = ?", userID, model.UserStatusPending).
		Updates(map[string]any{
			"status":            model.UserStatusActive,
			"email_verified_at": now,
			"updated_at":        now,
		})
	if err := result.Error; err != nil {
		return fmt.Errorf("failed to activate user: %w", err)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("用户 %s 不是待验证状态: %w", userID, model.ErrConflict)
	}
	return nil
}

// CountAdmins 统计角色为 admin 的用户数量（不论状态）。首次初始化的
// 判定用它：库里存在至少一个管理员即视为已初始化（api.md 第 13 节）。
func (s *Store) CountAdmins(ctx context.Context) (int64, error) {
	var count int64
	if err := dbtx.From(ctx, s.db).Model(&model.User{}).
		Where("role = ?", model.UserRoleAdmin).
		Count(&count).Error; err != nil {
		return 0, fmt.Errorf("failed to count admins: %w", err)
	}
	return count, nil
}

// CountActiveAdmins 统计状态为 active 的管理员数量，
// 供“不能停用最后一个管理员”的守卫使用。
func (s *Store) CountActiveAdmins(ctx context.Context) (int64, error) {
	var count int64
	if err := dbtx.From(ctx, s.db).Model(&model.User{}).
		Where("role = ? AND status = ?", model.UserRoleAdmin, model.UserStatusActive).
		Count(&count).Error; err != nil {
		return 0, fmt.Errorf("failed to count active admins: %w", err)
	}
	return count, nil
}

// UpdateQuotaByID 落属主的额度覆盖（api.md 第 11 节 quota 接口）：
// patch 里非 nil 落值，Clear 布尔把该列置空（跟全局默认）。调用方先做过
// 范围校验；这里只负责翻译成 UPDATE。
func (s *Store) UpdateQuotaByID(ctx context.Context, userID string, patch model.QuotaPatch, now time.Time) error {
	fields := map[string]any{"updated_at": now}
	if patch.MaxTokens != nil {
		fields["quota_max_tokens"] = *patch.MaxTokens
	}
	if patch.ClearMaxTokens {
		fields["quota_max_tokens"] = nil
	}
	if patch.MaxHolds != nil {
		fields["quota_max_holds"] = *patch.MaxHolds
	}
	if patch.ClearMaxHolds {
		fields["quota_max_holds"] = nil
	}
	result := dbtx.From(ctx, s.db).Model(&model.User{}).
		Where("id = ?", userID).
		Updates(fields)
	if err := result.Error; err != nil {
		return fmt.Errorf("failed to update user quota: %w", err)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("用户 %s 不存在: %w", userID, model.ErrNotFound)
	}
	return nil
}
