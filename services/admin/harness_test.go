package admin_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	repository "git.podcode.net/podcode/hermes/repository"
	adminrepo "git.podcode.net/podcode/hermes/repository/admin"
	apitokenrepo "git.podcode.net/podcode/hermes/repository/apitoken"
	auditrepo "git.podcode.net/podcode/hermes/repository/audit"
	userrepo "git.podcode.net/podcode/hermes/repository/user"
	servicesaccount "git.podcode.net/podcode/hermes/services/account"
	servicesadmin "git.podcode.net/podcode/hermes/services/admin"
	servicesaudit "git.podcode.net/podcode/hermes/services/audit"
	servicesauth "git.podcode.net/podcode/hermes/services/auth"
)

// shedCalls 记录 ShedForDisabledUser 的调用：停用级联的服务级断言用。
type shedCalls struct {
	userIDs []string
}

func (s *shedCalls) ShedForDisabledUser(_ context.Context, userID string) (int, error) {
	s.userIDs = append(s.userIDs, userID)
	return 0, nil
}

// harness 是管理域用例的宿主：真实仓储 + 假时钟 + 假邮件。
type harness struct {
	DB     *gorm.DB
	Clock  *clock.Fake
	Mail   *testkit.MailRecorder
	Sheds  *shedCalls
	Admins *adminrepo.Store
	Svc    *servicesadmin.Service
}

var startAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func start(t *testing.T) *harness {
	t.Helper()
	fake := clock.NewFake(startAt)
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "admin.db"))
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
	tokens := apitokenrepo.NewStore(db)
	admins := adminrepo.NewStore(db)
	auditRepo := auditrepo.NewStore(db)
	audits := servicesaudit.NewRecorder(auditRepo)
	tx := repository.NewTxRunner(db)
	hasher := crypto.NewDefaultHasher()
	mailRec := testkit.NewMailRecorder()
	authSvc := servicesauth.New(servicesauth.Config{
		Clock: fake, JWTSecret: "test-secret-0123456789abcdef0123456789abcdef",
		AccessTTL: 2 * time.Hour, RefreshTTL: 720 * time.Hour,
		Users: users, Sessions: users, Audit: audits, Hasher: hasher, Tx: tx,
	})
	accountSvc := servicesaccount.New(servicesaccount.Config{
		Clock: fake, PublicURL: "https://hermes.test", Mail: mailRec,
		Users: users, Audit: audits, Hasher: hasher, Tx: tx, Issuer: authSvc,
	})
	sheds := &shedCalls{}
	svc := servicesadmin.New(servicesadmin.Config{
		Clock:    fake,
		Admins:   admins,
		Audits:   auditRepo,
		Users:    users,
		Tokens:   tokens,
		Requests: sheds,
		Account:  accountSvc,
		Audit:    audits,
		Tx:       tx,
	})
	return &harness{DB: db, Clock: fake, Mail: mailRec, Sheds: sheds, Admins: admins, Svc: svc}
}

// seedUser 播种一个用户与默认设置，返回属主 ID。
func (h *harness) seedUser(t *testing.T, email, role, status string) string {
	t.Helper()
	now := h.Clock.Now()
	user := &model.User{
		ID: newID(), Email: email, PasswordHash: "x",
		Role: role, Status: status,
		EmailVerifiedAt: &now, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, h.DB.Create(user).Error)
	require.NoError(t, h.DB.Create(&model.UserSettings{
		UserID: user.ID, GraceSeconds: 15, WaitSeconds: 300,
		PresenceSeconds: 300, FollowupSeconds: 60,
		InstructionTTLHours: 72, Locale: "zh-CN",
		UpdatedAt: now, CreatedAt: now,
	}).Error)
	return user.ID
}

// seedLogin 播种一条未吊销的登录记录。
func (h *harness) seedLogin(t *testing.T, userID string) string {
	t.Helper()
	now := h.Clock.Now()
	row := &model.LoginSession{
		ID: newID(), UserID: userID, FamilyID: newID(),
		RefreshHash: newID(), UserAgent: "ua", IP: "127.0.0.1",
		LastSeenAt: now, ExpiresAt: now.Add(720 * time.Hour), CreatedAt: now,
	}
	require.NoError(t, h.DB.Create(row).Error)
	return row.ID
}

// seedToken 播种一条有效 API Token，返回 ID。
func (h *harness) seedToken(t *testing.T, userID string) string {
	t.Helper()
	tok := &model.APIToken{
		ID: newID(), UserID: userID, Name: "工作机",
		PublicID: newID()[:16], SecretHash: []byte("x"),
		Purpose: model.APITokenPurposeHooks, CreatedAt: h.Clock.Now(),
	}
	require.NoError(t, h.DB.Create(tok).Error)
	return tok.ID
}

// seedSetting 播种注册开关行。
func (h *harness) seedSetting(t *testing.T, mode string) {
	t.Helper()
	now := h.Clock.Now()
	require.NoError(t, h.DB.Create(&model.SystemSetting{
		Key:       model.SystemSettingKeyRegistrationMode,
		Value:     map[string]any{"mode": mode},
		UpdatedAt: now, CreatedAt: now,
	}).Error)
}

func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}

// 确认 mail.Message 被 import（MailRecorder 只在断言里用类型）。
var _ mail.Message
