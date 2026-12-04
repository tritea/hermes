package account_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	repository "git.podcode.net/podcode/hermes/repository"
	auditrepo "git.podcode.net/podcode/hermes/repository/audit"
	userrepo "git.podcode.net/podcode/hermes/repository/user"
	servicesaccount "git.podcode.net/podcode/hermes/services/account"
	servicesaudit "git.podcode.net/podcode/hermes/services/audit"
	servicesauth "git.podcode.net/podcode/hermes/services/auth"
)

// harness 是账户域用例的宿主：真实仓储 + 假时钟 + 假邮件 + 真实散列器。
type harness struct {
	DB    *gorm.DB
	Mail  *testkit.MailRecorder
	Clock *clock.Fake
	Auth  *servicesauth.Service
	Svc   *servicesaccount.Service
}

// start 装配账户服务（登录发行走 services/auth），全部用例共用。
func start(t *testing.T) *harness {
	t.Helper()
	return startAt(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
}

// startAt 与 start 相同，但起点时间可指定（假时钟测试用）。
func startAt(t *testing.T, start time.Time) *harness {
	t.Helper()
	fake := clock.NewFake(start)
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "account.db"))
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
	authSvc := servicesauth.New(servicesauth.Config{
		Clock: fake, JWTSecret: "test-secret-0123456789abcdef0123456789abcdef",
		AccessTTL: 2 * time.Hour, RefreshTTL: 720 * time.Hour,
		Users: users, Sessions: users, Audit: audits, Hasher: hasher, Tx: tx,
	})
	svc := servicesaccount.New(servicesaccount.Config{
		Clock: fake, PublicURL: "https://hermes.test", Mail: mail,
		Users: users, Audit: audits, Hasher: hasher, Tx: tx, Issuer: authSvc,
	})
	return &harness{DB: db, Mail: mail, Clock: fake, Auth: authSvc, Svc: svc}
}
