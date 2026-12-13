package user_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	"git.podcode.net/podcode/hermes/repository/user"
)

// openStore 打开临时库、迁移到最新并返回仓储。与生产同一份迁移。
func openStore(t *testing.T) (*gorm.DB, *user.Store) {
	t.Helper()
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "repo.db"))
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	sqlDB, err := db.DB()
	require.NoError(t, err)
	provider, err := migrate.NewProvider("sqlite", sqlDB)
	require.NoError(t, err)
	_, err = migrate.Up(context.Background(), provider)
	require.NoError(t, err)
	return db, user.NewStore(db)
}

func newUser(id, email string, now time.Time) *model.User {
	return &model.User{
		ID:           id,
		Email:        email,
		PasswordHash: "$argon2id$placeholder",
		Role:         model.UserRoleUser,
		Status:       model.UserStatusPending,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
}

func TestUserStore_CreateAndLoadByEmail(t *testing.T) {
	ctx := context.Background()
	_, store := openStore(t)
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, store.CreateUser(ctx, newUser("u1", "a@example.com", now)))

	got, err := store.GetUserByEmail(ctx, "a@example.com")
	require.NoError(t, err)
	assert.Equal(t, "u1", got.ID)
	assert.Equal(t, model.UserStatusPending, got.Status)

	_, err = store.GetUserByEmail(ctx, "missing@example.com")
	require.ErrorIs(t, err, model.ErrNotFound, "查不到必须返回 model.ErrNotFound")

	exists, err := store.EmailExists(ctx, "a@example.com")
	require.NoError(t, err)
	assert.True(t, exists)
	exists, err = store.EmailExists(ctx, "zz@example.com")
	require.NoError(t, err)
	assert.False(t, exists)

	any, err := store.HasAnyUser(ctx)
	require.NoError(t, err)
	assert.True(t, any, "有用户后 HasAnyUser 为真")
}

func TestUserStore_HasAnyUser_EmptyDatabase(t *testing.T) {
	_, store := openStore(t)
	any, err := store.HasAnyUser(context.Background())
	require.NoError(t, err)
	assert.False(t, any, "空库还没有用户")
}

func TestUserStore_ActivateAndSetStatus(t *testing.T) {
	ctx := context.Background()
	db, store := openStore(t)
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, store.CreateUser(ctx, newUser("u1", "a@example.com", now)))
	require.NoError(t, store.CreateUser(ctx, newUser("u2", "b@example.com", now)))
	verifiedAt := now.Add(time.Hour)

	// 条件激活：只对 pending 生效。
	require.NoError(t, store.ActivateUserByID(ctx, "u1", verifiedAt))
	var u model.User
	require.NoError(t, db.Where("id = ?", "u1").First(&u).Error)
	assert.Equal(t, model.UserStatusActive, u.Status)
	require.NotNil(t, u.EmailVerifiedAt)

	// 已激活的再激活一次：条件未命中 → ErrConflict。
	err := store.ActivateUserByID(ctx, "u1", verifiedAt)
	require.ErrorIs(t, err, model.ErrConflict)

	// 不存在的用户：条件未命中 → ErrConflict（不是裸主键入口）。
	err = store.ActivateUserByID(ctx, "ghost", verifiedAt)
	require.ErrorIs(t, err, model.ErrConflict)

	// 状态更新：命中返回 nil，不存在的 ID 返回 ErrNotFound。
	require.NoError(t, store.SetUserStatusByID(ctx, "u2", model.UserStatusDisabled, verifiedAt))
	// GORM 会把结构体里已存在的主键当查询条件：复用前必须清零。
	u = model.User{}
	require.NoError(t, db.Where("id = ?", "u2").First(&u).Error)
	assert.Equal(t, model.UserStatusDisabled, u.Status)
	err = store.SetUserStatusByID(ctx, "ghost", model.UserStatusDisabled, verifiedAt)
	require.ErrorIs(t, err, model.ErrNotFound)

	count, err := store.CountActiveAdmins(ctx)
	require.NoError(t, err)
	assert.Zero(t, count, "没有管理员时统计为 0")
}

func TestUserStore_EmailCodeLifecycle(t *testing.T) {
	ctx := context.Background()
	db, store := openStore(t)
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	first := &model.EmailCode{ID: "c1", UserID: "u1", CodeHash: "h1",
		Purpose: model.EmailCodePurposeVerifyEmail, ExpiresAt: now.Add(time.Hour), CreatedAt: now}
	require.NoError(t, store.CreateEmailCode(ctx, first))

	got, err := store.LatestEmailCodeByUser(ctx, "u1", model.EmailCodePurposeVerifyEmail)
	require.NoError(t, err)
	assert.Equal(t, "c1", got.ID)

	// 用途隔离：同一用户的 step_up 验证码不会顶掉注册验证码。
	step := &model.EmailCode{ID: "c2", UserID: "u1", CodeHash: "h2",
		Purpose: model.EmailCodePurposeStepUp, LoginSessionID: "s1",
		ExpiresAt: now.Add(time.Hour), CreatedAt: now.Add(time.Second)}
	require.NoError(t, store.CreateEmailCode(ctx, step))
	got, err = store.LatestEmailCodeByUser(ctx, "u1", model.EmailCodePurposeVerifyEmail)
	require.NoError(t, err)
	assert.Equal(t, "c1", got.ID, "注册流程只看到 verify_email 用途")

	// 属主隔离：别人的验证码查不到。
	_, err = store.LatestEmailCodeByUser(ctx, "u2", model.EmailCodePurposeVerifyEmail)
	require.ErrorIs(t, err, model.ErrNotFound, "user B 不能取到 user A 的验证码")

	// 错误尝试计数。
	attempts, err := store.BumpEmailCodeAttempts(ctx, "u1", "c1", model.EmailCodePurposeVerifyEmail)
	require.NoError(t, err)
	assert.Equal(t, 1, attempts)
	attempts, err = store.BumpEmailCodeAttempts(ctx, "u1", "c1", model.EmailCodePurposeVerifyEmail)
	require.NoError(t, err)
	assert.Equal(t, 2, attempts)

	// 条件消费：未消费时成功，重复消费返回 false；用途不符也不消费。
	consumed, err := store.ConsumeEmailCodeByID(ctx, "u1", "c1", model.EmailCodePurposeStepUp, now.Add(time.Minute))
	require.NoError(t, err)
	assert.False(t, consumed, "用途不符时不能消费")
	consumed, err = store.ConsumeEmailCodeByID(ctx, "u1", "c1", model.EmailCodePurposeVerifyEmail, now.Add(time.Minute))
	require.NoError(t, err)
	assert.True(t, consumed)
	consumed, err = store.ConsumeEmailCodeByID(ctx, "u1", "c1", model.EmailCodePurposeVerifyEmail, now.Add(time.Minute))
	require.NoError(t, err)
	assert.False(t, consumed, "已消费的验证码不能再消费")

	// 时间窗口计数。
	count, err := store.CountEmailCodesCreatedSince(ctx, "u1", model.EmailCodePurposeVerifyEmail, now.Add(-time.Minute))
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)
	count, err = store.CountEmailCodesCreatedSince(ctx, "u1", model.EmailCodePurposeVerifyEmail, now.Add(time.Minute))
	require.NoError(t, err)
	assert.Zero(t, count, "窗口以后的创建不算")

	// 作废全部未消费：不会碰已消费的行。
	require.NoError(t, store.CreateEmailCode(ctx, &model.EmailCode{ID: "c3", UserID: "u1", CodeHash: "h3",
		Purpose: model.EmailCodePurposeVerifyEmail, ExpiresAt: now.Add(time.Hour), CreatedAt: now}))
	require.NoError(t, store.ConsumeEmailCodesOf(ctx, "u1", model.EmailCodePurposeVerifyEmail, now.Add(time.Minute)))
	// 复用结构体前清零主键：GORM 会把已存在的主键当查询条件。
	var c1, c2, c3 model.EmailCode
	require.NoError(t, db.Where("id = ?", "c1").First(&c1).Error)
	require.NotNil(t, c1.ConsumedAt, "c1 保持已消费")
	require.NoError(t, db.Where("id = ?", "c2").First(&c2).Error)
	require.Nil(t, c2.ConsumedAt, "step_up 验证码不被 verify_email 的作废操作影响")
	require.NoError(t, db.Where("id = ?", "c3").First(&c3).Error)
	require.NotNil(t, c3.ConsumedAt, "c3 被作废")
}

func TestUserStore_SettingsAndLoginSessionAndPasswordReset(t *testing.T) {
	ctx := context.Background()
	db, store := openStore(t)
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, store.CreateUser(ctx, newUser("u1", "a@example.com", now)))

	require.NoError(t, store.CreateSettings(ctx, &model.UserSettings{UserID: "u1", Locale: "zh-CN", UpdatedAt: now, CreatedAt: now}))
	got, err := store.GetSettingsByUserID(ctx, "u1")
	require.NoError(t, err)
	assert.Equal(t, "zh-CN", got.Locale)
	_, err = store.GetSettingsByUserID(ctx, "u2")
	require.ErrorIs(t, err, model.ErrNotFound)

	require.NoError(t, store.CreateLoginSession(ctx, &model.LoginSession{
		ID: "s1", UserID: "u1", FamilyID: "s1", RefreshHash: "rh",
		UserAgent: "UA", IP: "1.2.3.4", LastSeenAt: now, ExpiresAt: now.Add(time.Hour), CreatedAt: now,
	}))
	var session model.LoginSession
	require.NoError(t, db.Where("id = ?", "s1").First(&session).Error)
	assert.Equal(t, "rh", session.RefreshHash)

	require.NoError(t, store.CreatePasswordReset(ctx, &model.PasswordReset{
		ID: "p1", UserID: "u1", TokenHash: "th", ExpiresAt: now.Add(time.Hour), CreatedAt: now, CreatedIP: "5.6.7.8",
	}))
	var reset model.PasswordReset
	require.NoError(t, db.Where("id = ?", "p1").First(&reset).Error)
	assert.Equal(t, "th", reset.TokenHash)
}

func TestUserStore_ListUsers_OrderByCreatedAt(t *testing.T) {
	ctx := context.Background()
	_, store := openStore(t)
	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, store.CreateUser(ctx, newUser("u1", "a@example.com", base)))
	require.NoError(t, store.CreateUser(ctx, newUser("u2", "b@example.com", base.Add(time.Second))))
	users, err := store.ListUsers(ctx)
	require.NoError(t, err)
	require.Len(t, users, 2)
	assert.Equal(t, "u1", users[0].ID, "按创建时间先后")
	assert.Equal(t, "u2", users[1].ID)
}

// TestUserStore_ErrorBranches 键冲突等错误分支：仓储要把数据库错误
// 包装后上抛，而不是吞掉。
func TestUserStore_ErrorBranches(t *testing.T) {
	ctx := context.Background()
	db, store := openStore(t)
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, store.CreateUser(ctx, newUser("u1", "a@example.com", now)))

	// 邮箱唯一约束：重复注册返回错误。
	err := store.CreateUser(ctx, newUser("u2", "a@example.com", now))
	require.Error(t, err, "重复邮箱必须报错")

	// 主键冲突：各表重复 ID 都返回错误。
	require.NoError(t, store.CreateEmailCode(ctx, &model.EmailCode{ID: "c1", UserID: "u1", CodeHash: "h", ExpiresAt: now, CreatedAt: now}))
	require.Error(t, store.CreateEmailCode(ctx, &model.EmailCode{ID: "c1", UserID: "u1", CodeHash: "h", ExpiresAt: now, CreatedAt: now}),
		"验证码重复 ID 必须报错")
	require.NoError(t, store.CreateSettings(ctx, &model.UserSettings{UserID: "u1", UpdatedAt: now, CreatedAt: now}))
	require.Error(t, store.CreateSettings(ctx, &model.UserSettings{UserID: "u1", UpdatedAt: now, CreatedAt: now}),
		"设置重复主键必须报错")
	require.NoError(t, store.CreateLoginSession(ctx, &model.LoginSession{ID: "s1", UserID: "u1", RefreshHash: "r", LastSeenAt: now, ExpiresAt: now, CreatedAt: now}))
	require.Error(t, store.CreateLoginSession(ctx, &model.LoginSession{ID: "s1", UserID: "u1", RefreshHash: "r2", LastSeenAt: now, ExpiresAt: now, CreatedAt: now}),
		"登录记录重复 ID 必须报错")
	require.NoError(t, store.CreatePasswordReset(ctx, &model.PasswordReset{ID: "p1", UserID: "u1", TokenHash: "t", ExpiresAt: now, CreatedAt: now}))
	require.Error(t, store.CreatePasswordReset(ctx, &model.PasswordReset{ID: "p1", UserID: "u1", TokenHash: "t2", ExpiresAt: now, CreatedAt: now}),
		"重置令牌重复 ID 必须报错")

	_ = db
}
