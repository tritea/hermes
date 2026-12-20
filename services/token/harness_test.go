package token_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	repository "git.podcode.net/podcode/hermes/repository"
	apitokenrepo "git.podcode.net/podcode/hermes/repository/apitoken"
	auditrepo "git.podcode.net/podcode/hermes/repository/audit"
	userrepo "git.podcode.net/podcode/hermes/repository/user"
	"git.podcode.net/podcode/hermes/services"
	servicesaudit "git.podcode.net/podcode/hermes/services/audit"
	servicestoken "git.podcode.net/podcode/hermes/services/token"
)

const testPublicURL = "https://hermes.test"

// harness 是 Token 域用例的宿主：真实仓储 + 假时钟。
type harness struct {
	DB        *gorm.DB
	Clock     *clock.Fake
	Users     *userrepo.Store
	Tokens    *apitokenrepo.Store
	Svc       *servicestoken.Service
	OnRevoked func(tokenID string)
}

// start 装配 Token 服务（起点 2026-01-01）。
func start(t *testing.T) *harness {
	t.Helper()
	return startAt(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
}

func startAt(t *testing.T, start time.Time) *harness {
	t.Helper()
	fake := clock.NewFake(start)
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "token.db"))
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
	audits := servicesaudit.NewRecorder(auditrepo.NewStore(db))
	tx := repository.NewTxRunner(db)
	var h *harness
	svc := servicestoken.New(servicestoken.Config{
		Clock:     fake,
		PublicURL: testPublicURL,
		Tokens:    tokens,
		Users:     users,
		Settings:  users,
		Audit:     audits,
		Tx:        tx,
		OnRevoked: func(tokenID string) {
			if h != nil && h.OnRevoked != nil {
				h.OnRevoked(tokenID)
			}
		},
	})
	h = &harness{DB: db, Clock: fake, Users: users, Tokens: tokens, Svc: svc}
	return h
}

// seedUser 直接播种一个用户与默认设置行，返回属主 ID。
func (h *harness) seedUser(t *testing.T, email, role, status string, quota *int) string {
	t.Helper()
	now := h.Clock.Now()
	u := &model.User{
		ID: newID(), Email: email, PasswordHash: "$argon2id$placeholder",
		Role: role, Status: status,
		QuotaMaxTokens: quota,
		CreatedAt:      now, UpdatedAt: now,
	}
	require.NoError(t, h.Users.CreateUser(context.Background(), u))
	require.NoError(t, h.Users.CreateSettings(context.Background(), &model.UserSettings{
		UserID: u.ID, NotifyHourlyCap: model.NotifyHourlyCapDefault,
		GraceSeconds: 15, WaitSeconds: 300, PresenceSeconds: 300,
		FollowupSeconds: 60, InstructionTTLHours: 72, Locale: "zh-CN",
		UpdatedAt: now, CreatedAt: now,
	}))
	return u.ID
}

// seedToken 按真实散列播种一条 Token：绕开数量守卫与审计（它们是
// Create 用例自己的职责），返回明文供 hook 鉴权用例使用。
func (h *harness) seedToken(t *testing.T, userID, name string, opts ...func(*model.APIToken)) string {
	t.Helper()
	plain, publicID, secretHash, err := crypto.NewAPIToken()
	require.NoError(t, err)
	now := h.Clock.Now()
	tok := &model.APIToken{
		ID: newID(), UserID: userID, Name: name, PublicID: publicID,
		SecretHash: secretHash, Purpose: model.APITokenPurposeHooks, CreatedAt: now,
	}
	for _, opt := range opts {
		opt(tok)
	}
	require.NoError(t, h.Tokens.CreateAPIToken(context.Background(), tok))
	return plain
}

// ctxIP 是带客户端地址的 context：服务层从 context 取 IP（pkg/contextx）。
func ctxIP() context.Context {
	return contextx.WithIP(context.Background(), "1.2.3.4")
}

// mustCreate 走真实业务路径创建一条 Token，返回明文与记录。
func (h *harness) mustCreate(t *testing.T, userID, name string) (string, model.APIToken) {
	t.Helper()
	issued, err := h.Svc.Create(ctxIP(), userID, servicestoken.CreateInput{Name: name})
	require.NoError(t, err)
	return issued.Plaintext, issued.Token
}

// statusOf 与 codeOf 取业务错误的 HTTP 状态码与稳定码；err 必须是 *services.Error。
func statusOf(t *testing.T, err error) int {
	t.Helper()
	require.Error(t, err)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	return e.Status
}

func codeOf(t *testing.T, err error) string {
	t.Helper()
	var e *services.Error
	require.ErrorAs(t, err, &e)
	return e.Code
}

func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}
