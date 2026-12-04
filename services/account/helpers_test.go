package account_test

import (
	"context"
	"errors"
	"fmt"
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
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	repository "git.podcode.net/podcode/hermes/repository"
	auditrepo "git.podcode.net/podcode/hermes/repository/audit"
	userrepo "git.podcode.net/podcode/hermes/repository/user"
	"git.podcode.net/podcode/hermes/services"
	servicesaccount "git.podcode.net/podcode/hermes/services/account"
	servicesaudit "git.podcode.net/podcode/hermes/services/audit"
	servicesauth "git.podcode.net/podcode/hermes/services/auth"
)

// emailAt 生成第 n 个不重复的邮箱。
func emailAt(n int) string {
	return fmt.Sprintf("user%d@example.com", n)
}

// svcErr 取出业务错误；err 必须是 *services.Error。
func svcErr(t *testing.T, err error) *services.Error {
	t.Helper()
	require.Error(t, err)
	var e *services.Error
	require.ErrorAs(t, err, &e, "业务层失败必须返回 *services.Error")
	return e
}

// statusOf 取业务错误的 HTTP 状态码。
func statusOf(t *testing.T, err error) int {
	t.Helper()
	return svcErr(t, err).Status
}

// codeOf 取业务错误的稳定错误码。
func codeOf(t *testing.T, err error) string {
	t.Helper()
	return svcErr(t, err).Code
}

// requireRateLimited 断言错误是 429 rate_limited 且 retry_after 大于 0。
func requireRateLimited(t *testing.T, err error, msg string) {
	t.Helper()
	e := svcErr(t, err)
	require.Equal(t, 429, e.Status, msg)
	require.Equal(t, "rate_limited", e.Code)
	assert.Positive(t, e.RetryAfterSeconds(), "429 必须带 retry_after")
}

// requireValidation 断言错误是 400 validation_failed 且命中字段与规则。
func requireValidation(t *testing.T, err error, field, rule string) {
	t.Helper()
	e := svcErr(t, err)
	require.Equal(t, 400, e.Status)
	require.Equal(t, "validation_failed", e.Code)
	for _, issue := range e.Details {
		if issue.Field == field {
			assert.Equal(t, rule, issue.Rule, "字段 %s 命中的规则", field)
			return
		}
	}
	t.Fatalf("details 里没有字段 %s：%v", field, e.Details)
}

// bootstrap 用管理员路径建第一个用户：注册从此开放（测试用）。
// 幂等：库里已有用户就不再创建。
func bootstrap(t *testing.T, h *harness, email string) {
	t.Helper()
	var count int64
	require.NoError(t, h.DB.Model(&model.User{}).Count(&count).Error)
	if count > 0 {
		return
	}
	_, err := h.Svc.CreateVerifiedUser(context.Background(), email, "pw-12345678", "admin")
	require.NoError(t, err)
}

// ctxIP 返回带客户地址的 context：服务从 ctx 读元数据（pkg/contextx），
// 测试在传输层之外直接写入。
func ctxIP(ip string) context.Context {
	return contextx.WithIP(context.Background(), ip)
}

// registerT 注册一个用户并断言成功（测试用）。
func registerT(t *testing.T, h *harness, email, password, ip string) {
	t.Helper()
	require.NoError(t, h.Svc.Register(ctxIP(ip),
		servicesaccount.RegisterInput{Email: email, Password: password}))
}

// failingSender 是恒定失败的假渠道：覆盖发信失败只进日志的分支。
type failingSender struct{}

func (failingSender) Send(context.Context, mail.Message) error {
	return errMailDown
}

var errMailDown = errors.New("smtp down")

// startWithFailingMail 与 start 相同，但邮件渠道恒定失败。
func startWithFailingMail(t *testing.T) *harness {
	t.Helper()
	fake := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "account-fail.db"))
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
	authSvc := servicesauth.New(servicesauth.Config{
		Clock: fake, JWTSecret: "test-secret-0123456789abcdef0123456789abcdef",
		AccessTTL: 2 * time.Hour, RefreshTTL: 720 * time.Hour,
		Users: users, Sessions: users, Audit: audits, Hasher: hasher, Tx: tx,
	})
	svc := servicesaccount.New(servicesaccount.Config{
		Clock: fake, PublicURL: "https://hermes.test", Mail: failingSender{},
		Users: users, Audit: audits, Hasher: hasher, Tx: tx, Issuer: authSvc,
	})
	return &harness{DB: db, Mail: testkit.NewMailRecorder(), Clock: fake, Auth: authSvc, Svc: svc}
}
