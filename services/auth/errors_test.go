package auth_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/jwtauth"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	repository "git.podcode.net/podcode/hermes/repository"
	auditrepo "git.podcode.net/podcode/hermes/repository/audit"
	userrepo "git.podcode.net/podcode/hermes/repository/user"
	"git.podcode.net/podcode/hermes/services"
	servicesaudit "git.podcode.net/podcode/hermes/services/audit"
	servicesauth "git.podcode.net/podcode/hermes/services/auth"
)

var errDown = errors.New("db down")

// failingMail 恒定失败的假渠道：发信失败必须只进日志。
type failingMail struct{}

func (failingMail) Send(context.Context, mail.Message) error { return errDown }

// brokenSessions 恒定失败的登录记录仓储。
type brokenSessions struct{ servicesauth.LoginSessionStore }

func (brokenSessions) CreateLoginSession(context.Context, *model.LoginSession) error { return errDown }
func (brokenSessions) GetLoginSessionByRefreshHash(context.Context, string) (*model.LoginSession, error) {
	return nil, errDown
}
func (brokenSessions) GetLoginSessionByID(context.Context, string, string) (*model.LoginSession, error) {
	return nil, errDown
}
func (brokenSessions) ListLoginSessionsByUser(context.Context, string) ([]model.LoginSession, error) {
	return nil, errDown
}
func (brokenSessions) CountLoginSessionsByUserAgentSince(context.Context, string, string, time.Time) (int64, error) {
	return 0, errDown
}
func (brokenSessions) RevokeLoginSessionByID(context.Context, string, string, string, time.Time) (bool, error) {
	return false, errDown
}
func (brokenSessions) RevokeLoginSessionsOfFamily(context.Context, string, string, string, time.Time) (int64, error) {
	return 0, errDown
}
func (brokenSessions) RevokeLoginSessionsOf(context.Context, string, string, string, time.Time) (int64, error) {
	return 0, errDown
}

// brokenUsers 恒定失败的用户仓储。
type brokenUsers struct{ servicesauth.UserStore }

func (brokenUsers) GetUserByEmail(context.Context, string) (*model.User, error) { return nil, errDown }
func (brokenUsers) GetUserByID(context.Context, string) (*model.User, error)    { return nil, errDown }
func (brokenUsers) GetSettingsByUserID(context.Context, string) (*model.UserSettings, error) {
	return nil, errDown
}
func (brokenUsers) UpdateUserPasswordByID(context.Context, string, string, time.Time) error {
	return errDown
}

// brokenHarness 装配一个登录记录/用户仓储会失败、邮件会失败的服务。
func brokenHarness(t *testing.T) *harness {
	t.Helper()
	fake := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "auth-broken.db"))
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

	users := userrepo.NewStore(db)
	audits := servicesaudit.NewRecorder(auditrepo.NewStore(db))
	tx := repository.NewTxRunner(db)
	hasher := crypto.NewDefaultHasher()
	svc := servicesauth.New(servicesauth.Config{
		Clock: fake, JWTSecret: testSecret,
		AccessTTL: 2 * time.Hour, RefreshTTL: 720 * time.Hour,
		Users:    brokenUsers{users},
		Sessions: brokenSessions{users},
		Audit:    audits, Hasher: hasher, Tx: tx,
		Mail: failingMail{},
	})
	return &harness{DB: db, Clock: fake, Users: users, Mail: testkit.NewMailRecorder(), Svc: svc}
}

// TestErrorPaths_WrapNotLeak 仓储故障一律包装成普通错误上抛（接口层按
// 500 处理、不泄漏细节），新设备判定失败按已知设备放行（宁漏勿误），
// 发信失败只进日志不 panic。
func TestErrorPaths_WrapNotLeak(t *testing.T) {
	h := brokenHarness(t)
	ctx := context.Background()
	h.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)

	// 登录：用户仓储故障走包装错误（不是 *services.Error）。
	_, err := loginAs(t, h, "u@example.com", "pw-12345678", "1.2.3.4", "UA/1")
	require.Error(t, err)
	var svcErr *services.Error
	require.NotErrorAs(t, err, &svcErr, "仓储故障不得伪装成业务错误码")

	// 续期：按散列查询故障 → 包装错误。
	_, err = h.Svc.Refresh(ctx, "whatever")
	require.Error(t, err)
	require.NotErrorAs(t, err, &svcErr)

	// 退出：查询故障 → 包装错误。
	err = h.Svc.Logout(ctx, "whatever")
	require.Error(t, err)
	require.NotErrorAs(t, err, &svcErr)

	// Access token 校验：会话查询故障 → 包装错误（先签一个合法 token）。
	access, err := jwtauth.IssueAccess([]byte(testSecret), "u1", "s1", h.Clock.Now(), time.Hour)
	require.NoError(t, err)
	_, _, err = h.Svc.Authenticate(ctx, access)
	require.Error(t, err)
	require.NotErrorAs(t, err, &svcErr)

	// 新设备判定：查询失败按已知设备处理（不发邮件也不阻断）。
	assert.False(t, h.Svc.IsNewDevice(contextx.WithUserAgent(ctx, "UA/1"), "u1"))

	// 改密码：用户查询故障 → 包装错误。
	err = h.Svc.ChangePassword(ctx, "u1", "s1", "pw-12345678", "new-password-9")
	require.Error(t, err)
	require.NotErrorAs(t, err, &svcErr)

	// 发信失败不 panic：新设备提醒与重放提醒都只进日志。
	h.Svc.NotifyNewDevice(ctx, "u@example.com", h.Clock.Now())

	// 重放提醒的发信失败走真实路径：真仓储 + 失败邮件，
	// 登录→续期→重放，响应仍是 401。
	real := start(t)
	real.seedUser(t, "r@example.com", "pw-12345678", "user", model.UserStatusActive)
	first := mustLoginAs(t, real, "r@example.com", "pw-12345678", "1.2.3.4", "UA/1")
	second, err := real.Svc.Refresh(ctx, first.RefreshToken)
	require.NoError(t, err)
	_, err = real.Svc.Refresh(contextx.WithIP(ctx, "9.9.9.9"), first.RefreshToken)
	var e *services.Error
	require.ErrorAs(t, err, &e, "重放回应是业务错误 401")
	assert.Equal(t, 401, e.Status)
	_ = second
}

// hookSessions / hookUsers 在真实仓储外包一层：指定的操作失败一次，
// 其余透传。用来覆盖“读得到、写失败”的中途故障分支。
type hookSessions struct {
	servicesauth.LoginSessionStore
	failCreate bool
	failRevoke bool
}

func (s hookSessions) CreateLoginSession(ctx context.Context, session *model.LoginSession) error {
	if s.failCreate {
		return errDown
	}
	return s.LoginSessionStore.CreateLoginSession(ctx, session)
}

func (s hookSessions) RevokeLoginSessionByID(ctx context.Context, userID, sessionID, reason string, now time.Time) (bool, error) {
	if s.failRevoke {
		return false, errDown
	}
	return s.LoginSessionStore.RevokeLoginSessionByID(ctx, userID, sessionID, reason, now)
}

type hookUsers struct {
	servicesauth.UserStore
	failSettings bool
	failPassword bool
}

func (u hookUsers) GetSettingsByUserID(ctx context.Context, userID string) (*model.UserSettings, error) {
	if u.failSettings {
		return nil, errDown
	}
	return u.UserStore.GetSettingsByUserID(ctx, userID)
}

func (u hookUsers) UpdateUserPasswordByID(ctx context.Context, userID, hash string, now time.Time) error {
	if u.failPassword {
		return errDown
	}
	return u.UserStore.UpdateUserPasswordByID(ctx, userID, hash, now)
}

// brokenAudit 审计恒定失败：审计写不进去必须回滚业务，不能静默通过。
type brokenAudit struct{ servicesauth.AuditRecorder }

func (brokenAudit) Record(context.Context, model.AuditEntry) error { return errDown }

// harnessOn 在 base 的数据库与事务上重建服务：只把仓储换成挂钩后的实现，
// 用户、登录、审计与业务写都在同一个库里（否则回滚断言对不上库）。
func harnessOn(t *testing.T, base *harness, sessions servicesauth.LoginSessionStore, users servicesauth.UserStore, audit servicesauth.AuditRecorder) *harness {
	t.Helper()
	repo := userrepo.NewStore(base.DB)
	if users == nil {
		users = repo
	}
	if sessions == nil {
		sessions = repo
	}
	if audit == nil {
		audit = servicesaudit.NewRecorder(auditrepo.NewStore(base.DB))
	}
	svc := servicesauth.New(servicesauth.Config{
		Clock: base.Clock, JWTSecret: testSecret,
		AccessTTL: 2 * time.Hour, RefreshTTL: 720 * time.Hour,
		Users: users, Sessions: sessions, Audit: audit,
		Hasher: crypto.NewDefaultHasher(),
		Tx:     repository.NewTxRunner(base.DB),
	})
	return &harness{DB: base.DB, Clock: base.Clock, Users: repo, Mail: base.Mail, Svc: svc}
}

// TestMidFlightFailures_RollBack 写入中途的仓储与审计故障：业务回滚、
// 错误包装上抛，不伪装成业务错误码。
func TestMidFlightFailures_RollBack(t *testing.T) {
	ctx := contextx.WithIP(context.Background(), "1.2.3.4")

	t.Run("login_create_session_fails", func(t *testing.T) {
		base := start(t)
		base.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
		users := userrepo.NewStore(base.DB)
		h := harnessOn(t, base, hookSessions{LoginSessionStore: users, failCreate: true}, nil, nil)
		_, err := h.Svc.Login(ctx, servicesauth.LoginInput{Email: "u@example.com", Password: "pw-12345678"})
		require.Error(t, err)
		var e *services.Error
		require.NotErrorAs(t, err, &e)
		var count int64
		require.NoError(t, base.DB.Model(&model.LoginSession{}).Count(&count).Error)
		assert.Zero(t, count, "落登录失败必须整体回滚")
	})

	t.Run("login_settings_fail", func(t *testing.T) {
		base := start(t)
		base.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
		users := userrepo.NewStore(base.DB)
		h := harnessOn(t, base, nil, hookUsers{UserStore: users, failSettings: true}, nil)
		_, err := h.Svc.Login(ctx, servicesauth.LoginInput{Email: "u@example.com", Password: "pw-12345678"})
		require.Error(t, err)
		var e *services.Error
		require.NotErrorAs(t, err, &e)
	})

	t.Run("refresh_create_fails", func(t *testing.T) {
		base := start(t)
		base.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
		users := userrepo.NewStore(base.DB)
		okHarness := harnessOn(t, base, nil, nil, nil)
		issued, err := okHarness.Svc.Login(ctx, servicesauth.LoginInput{Email: "u@example.com", Password: "pw-12345678"})
		require.NoError(t, err)
		h := harnessOn(t, base, hookSessions{LoginSessionStore: users, failCreate: true}, nil, nil)
		_, err = h.Svc.Refresh(ctx, issued.RefreshToken)
		require.Error(t, err)
		var e *services.Error
		require.NotErrorAs(t, err, &e)
		var row model.LoginSession
		require.NoError(t, base.DB.Where("refresh_hash = ?", crypto.HashToken(issued.RefreshToken)).First(&row).Error)
		assert.Nil(t, row.RevokedAt, "轮换失败必须回滚吊销")
	})

	t.Run("refresh_settings_fail", func(t *testing.T) {
		base := start(t)
		base.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
		users := userrepo.NewStore(base.DB)
		okHarness := harnessOn(t, base, nil, nil, nil)
		issued, err := okHarness.Svc.Login(ctx, servicesauth.LoginInput{Email: "u@example.com", Password: "pw-12345678"})
		require.NoError(t, err)
		h := harnessOn(t, base, nil, hookUsers{UserStore: users, failSettings: true}, nil)
		_, err = h.Svc.Refresh(ctx, issued.RefreshToken)
		require.Error(t, err)
		var e *services.Error
		require.NotErrorAs(t, err, &e)
	})

	t.Run("change_password_write_fails", func(t *testing.T) {
		base := start(t)
		base.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
		users := userrepo.NewStore(base.DB)
		okHarness := harnessOn(t, base, nil, nil, nil)
		issued, err := okHarness.Svc.Login(ctx, servicesauth.LoginInput{Email: "u@example.com", Password: "pw-12345678"})
		require.NoError(t, err)
		sid := sessionIDOf(t, okHarness, issued.AccessToken)
		h := harnessOn(t, base, nil, hookUsers{UserStore: users, failPassword: true}, nil)
		err = h.Svc.ChangePassword(ctx, issued.User.ID, sid, "pw-12345678", "new-password-9")
		require.Error(t, err)
		var e *services.Error
		require.NotErrorAs(t, err, &e)
	})

	t.Run("audit_fails_block_logout_and_revoke", func(t *testing.T) {
		base := start(t)
		base.seedUser(t, "u@example.com", "pw-12345678", "user", model.UserStatusActive)
		okHarness := harnessOn(t, base, nil, nil, nil)
		phone, err := okHarness.Svc.Login(ctx, servicesauth.LoginInput{Email: "u@example.com", Password: "pw-12345678"})
		require.NoError(t, err)
		desktop, err := okHarness.Svc.Login(ctx, servicesauth.LoginInput{Email: "u@example.com", Password: "pw-12345678"})
		require.NoError(t, err)
		phoneSid := sessionIDOf(t, okHarness, phone.AccessToken)
		desktopSid := sessionIDOf(t, okHarness, desktop.AccessToken)

		noAudit := harnessOn(t, base, nil, nil, brokenAudit{})
		err = noAudit.Svc.Logout(ctx, phone.RefreshToken)
		require.Error(t, err)
		var e *services.Error
		require.NotErrorAs(t, err, &e)
		var row model.LoginSession
		require.NoError(t, base.DB.Where("refresh_hash = ?", crypto.HashToken(phone.RefreshToken)).First(&row).Error)
		assert.Nil(t, row.RevokedAt, "审计失败必须回滚吊销")

		err = noAudit.Svc.RevokeSession(ctx, desktop.User.ID, desktopSid, phoneSid)
		require.Error(t, err)
		require.NotErrorAs(t, err, &e)
	})
}
