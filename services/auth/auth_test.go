package auth_test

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
	"git.podcode.net/podcode/hermes/pkg/migrate"
	repository "git.podcode.net/podcode/hermes/repository"
	auditrepo "git.podcode.net/podcode/hermes/repository/audit"
	userrepo "git.podcode.net/podcode/hermes/repository/user"
	"git.podcode.net/podcode/hermes/services"
	servicesaudit "git.podcode.net/podcode/hermes/services/audit"
	servicesauth "git.podcode.net/podcode/hermes/services/auth"
)

const testSecret = "test-secret-0123456789abcdef0123456789abcdef"

// harness 是认证域用例的宿主：真实仓储 + 假时钟 + 记录型假邮件 + 真实散列器。
type harness struct {
	DB    *gorm.DB
	Clock *clock.Fake
	Users *userrepo.Store
	Mail  *testkit.MailRecorder
	Svc   *servicesauth.Service
}

// start 装配认证服务（起点 2026-01-01）。
func start(t *testing.T) *harness {
	t.Helper()
	return startAt(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
}

// startAt 指定假时钟起点。
func startAt(t *testing.T, start time.Time) *harness {
	t.Helper()
	fake := clock.NewFake(start)
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "auth.db"))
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
	mail := testkit.NewMailRecorder()
	svc := servicesauth.New(servicesauth.Config{
		Clock: fake, JWTSecret: testSecret,
		AccessTTL: 2 * time.Hour, RefreshTTL: 720 * time.Hour,
		Users: users, Sessions: users, Audit: audits, Hasher: hasher, Tx: tx,
		Mail: mail,
		StepUp: servicesauth.StepUpConfig{
			Enabled:        true,
			UnlockTTL:      30 * time.Minute,
			CodeTTL:        10 * time.Minute,
			ResendCooldown: 60 * time.Second,
			MaxAttempts:    5,
			LockDuration:   30 * time.Minute,
		},
	})
	return &harness{DB: db, Clock: fake, Users: users, Mail: mail, Svc: svc}
}

// seedUser 直接播种一个用户：绕开业务层（account 服务会引依赖环），
// 口令散列用独立的散列器算好。
func (h *harness) seedUser(t *testing.T, email, password, role, status string) string {
	t.Helper()
	hasher := crypto.NewDefaultHasher()
	hash, err := hasher.Hash(password)
	require.NoError(t, err)
	now := h.Clock.Now()
	user := userFor(email, hash, role, status, now)
	require.NoError(t, h.Users.CreateUser(context.Background(), user))
	require.NoError(t, h.Users.CreateSettings(context.Background(), settingsFor(user.ID, now)))
	return user.ID
}

// statusOf 取业务错误的 HTTP 状态码；err 必须是 *services.Error。
func statusOf(t *testing.T, err error) int {
	t.Helper()
	require.Error(t, err)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	return e.Status
}

// userFor 拼一个待播种的用户。
func userFor(email, hash, role, status string, now time.Time) *model.User {
	return &model.User{
		ID:           newID(),
		Email:        email,
		PasswordHash: hash,
		Role:         role,
		Status:       status,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
}

// settingsFor 拼默认设置行。
func settingsFor(userID string, now time.Time) *model.UserSettings {
	return &model.UserSettings{
		UserID:              userID,
		GraceSeconds:        15,
		WaitSeconds:         300,
		PresenceSeconds:     300,
		FollowupSeconds:     60,
		InstructionTTLHours: 72,
		Locale:              "zh-CN",
		UpdatedAt:           now,
		CreatedAt:           now,
	}
}

// newID 生成 UUIDv7；熵不足退回 v4。
func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}
