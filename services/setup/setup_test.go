package setup_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/services"
	"git.podcode.net/podcode/hermes/services/setup"
)

// fakeUsers 是可控的管理员计数。
type fakeUsers struct{ admins int64 }

func (f *fakeUsers) CountAdmins(context.Context) (int64, error) { return f.admins, nil }

// fakeSettings 没有 SMTP 覆盖行。
type fakeSettings struct{}

func (fakeSettings) GetSystemSetting(context.Context, string) (*model.SystemSetting, error) {
	return nil, model.ErrNotFound
}

func (fakeSettings) UpsertSystemSetting(context.Context, *model.SystemSetting) error { return nil }

// fakeAccount 创建一个已验证用户，并把管理员计数加一。
type fakeAccount struct{ users *fakeUsers }

func (f *fakeAccount) CreateVerifiedUser(_ context.Context, email, _, role string) (*model.User, error) {
	f.users.admins++
	now := time.Now().UTC()
	return &model.User{
		ID: "u1", Email: email, Role: role, Status: model.UserStatusActive,
		EmailVerifiedAt: &now, CreatedAt: now, UpdatedAt: now,
	}, nil
}

// fakeIssuer 返回一对固定令牌。
type fakeIssuer struct{}

func (fakeIssuer) IssueLogin(context.Context, *model.User) (model.IssuedLogin, error) {
	return model.IssuedLogin{AccessToken: "access", RefreshToken: "refresh"}, nil
}

func quietLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newService 装配一个固定初始化码、未初始化的服务。
func newService(t *testing.T, users *fakeUsers) *setup.Service {
	t.Helper()
	svc, err := setup.New(setup.Config{
		Clock:                   clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Users:                   users,
		Settings:                fakeSettings{},
		Account:                 &fakeAccount{users: users},
		Issuer:                  fakeIssuer{},
		BaseSMTP:                mail.SMTPConfig{Host: "smtp.test", Port: 587, From: "H <h@x.test>", Encryption: "starttls"},
		RegistrationModeDefault: model.RegistrationModeOpen,
		CodeFromConfig:          "AB12CD34",
		Log:                     quietLog(),
	})
	require.NoError(t, err)
	return svc
}

// TestCode_StopsAfterInitialization：未初始化时 Code 返回初始化码；
// 初始化成功后（存在管理员）恒返回空串，启动日志不会再打印它。
func TestCode_StopsAfterInitialization(t *testing.T) {
	users := &fakeUsers{}
	svc := newService(t, users)
	ctx := context.Background()

	code, err := svc.Code(ctx)
	require.NoError(t, err)
	assert.Equal(t, "AB12CD34", code)

	_, err = svc.Setup(ctx, setup.SetupInput{
		Code:             "ab12cd34", // 大小写不敏感
		Email:            "a@b.c",
		Password:         "password",
		RegistrationMode: model.RegistrationModeOpen,
	})
	require.NoError(t, err)

	code, err = svc.Code(ctx)
	require.NoError(t, err)
	assert.Empty(t, code, "初始化后不得再暴露初始化码")
}

// TestSetup_AlreadyInitialized：已有管理员时提交回 409。
func TestSetup_AlreadyInitialized(t *testing.T) {
	users := &fakeUsers{admins: 1}
	svc := newService(t, users)
	_, err := svc.Setup(context.Background(), setup.SetupInput{
		Code: "AB12CD34", Email: "a@b.c", Password: "password", RegistrationMode: model.RegistrationModeOpen,
	})
	require.Error(t, err)
	var svcErr *services.Error
	require.True(t, errors.As(err, &svcErr))
	assert.Equal(t, 409, svcErr.Status)
	assert.Equal(t, model.CodeAlreadyInitialized, svcErr.Code)
}

// TestSetup_WrongCode：码错误回 403，且不创建用户。
func TestSetup_WrongCode(t *testing.T) {
	users := &fakeUsers{}
	svc := newService(t, users)
	_, err := svc.Setup(context.Background(), setup.SetupInput{
		Code: "WRONG999", Email: "a@b.c", Password: "password", RegistrationMode: model.RegistrationModeOpen,
	})
	require.Error(t, err)
	var svcErr *services.Error
	require.True(t, errors.As(err, &svcErr))
	assert.Equal(t, 403, svcErr.Status)
	assert.Equal(t, model.CodeInvalidSetupCode, svcErr.Code)
	assert.Zero(t, users.admins)
}
