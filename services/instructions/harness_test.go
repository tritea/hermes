package instructions_test

import (
	"context"
	"encoding/base64"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	"git.podcode.net/podcode/hermes/repository"
	"git.podcode.net/podcode/hermes/repository/codec"
	instructionrepo "git.podcode.net/podcode/hermes/repository/instruction"
	sessionrepo "git.podcode.net/podcode/hermes/repository/session"
	userrepo "git.podcode.net/podcode/hermes/repository/user"
	userfeedrepo "git.podcode.net/podcode/hermes/repository/userfeed"
	servicesinstructions "git.podcode.net/podcode/hermes/services/instructions"
	servicesuserfeed "git.podcode.net/podcode/hermes/services/userfeed"
)

// harness 是指令服务用例的宿主：真实仓储 + 假时钟 + 真实事件流服务。
type harness struct {
	DB    *gorm.DB
	Clock *clock.Fake
	Bus   *realtime.Bus
	Feed  *servicesuserfeed.Service
	Svc   *servicesinstructions.Service
	// UserIDA / UserB 是两个属主；SessionA 是 UserA 名下的会话行。
	UserID      string
	OtherID     string
	SessionID   string
	ClaudeKey   string
	Instruction *instructionrepo.Store
}

func start(t *testing.T) *harness {
	t.Helper()
	fake := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "instructions.db"))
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
	userA, userB := seedUser(t, db, fake, "a@example.com"), seedUser(t, db, fake, "b@example.com")

	// UserA 名下的一个会话行：指令都下给它。
	sessions := sessionrepo.NewStore(db)
	now := fake.Now()
	sess := &model.ClaudeSession{
		ID: newID(), UserID: userA, APITokenID: newID(), SessionKey: "sess-key-1",
		State: model.ClaudeSessionStateRunning, FirstSeenAt: now, CreatedAt: now,
	}
	require.NoError(t, db.Create(sess).Error)

	tx := repository.NewTxRunner(db)
	bus := realtime.NewBus()
	feed := servicesuserfeed.New(servicesuserfeed.Config{Clock: fake, Tx: tx,
		Events: userfeedrepo.NewStore(db), Bus: bus})
	instructions := newInstructionStore(t, db)
	svc := servicesinstructions.New(servicesinstructions.Config{
		Clock: fake, Tx: tx,
		Store:    instructions,
		Sessions: sessions,
		Settings: users,
		Feed:     feed,
		Bus:      bus,
	})
	return &harness{
		DB: db, Clock: fake, Bus: bus, Feed: feed, Svc: svc,
		UserID: userA, OtherID: userB, SessionID: sess.ID, ClaudeKey: sess.SessionKey,
		Instruction: instructions,
	}
}

// newInstructionStore 构造绑定测试密钥表的指令仓储（票 15 起 Body 按记录
// 加密，仓储不允许无密钥构造）。
func newInstructionStore(t *testing.T, db *gorm.DB) *instructionrepo.Store {
	t.Helper()
	master := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	keys, err := crypto.NewKeyring(map[string]string{"k1": master}, "k1")
	require.NoError(t, err)
	store, err := instructionrepo.NewStore(db, codec.New(keys))
	require.NoError(t, err)
	return store
}

// seedUser 直接种一个用户（绕开注册流程）。
func seedUser(t *testing.T, db *gorm.DB, fake *clock.Fake, email string) string {
	t.Helper()
	now := fake.Now()
	u := &model.User{ID: newID(), Email: email, PasswordHash: "x",
		Role: model.UserRoleUser, Status: model.UserStatusActive, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, db.Create(u).Error)
	require.NoError(t, db.Create(&model.UserSettings{
		UserID: u.ID, InstructionTTLHours: 72, Locale: "zh-CN",
		UpdatedAt: now, CreatedAt: now,
	}).Error)
	return u.ID
}

func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}

// create 是下一条指令的便捷入口：默认下给 SessionA、来源 web。
func (h *harness) create(t *testing.T, body string) *model.Instruction {
	t.Helper()
	return h.createAs(t, h.UserID, h.SessionID, body)
}

func (h *harness) createAs(t *testing.T, userID, sessionID, body string) *model.Instruction {
	t.Helper()
	row, err := h.Svc.CreateWithDelivery(context.Background(), userID, sessionID, body, model.InstructionViaWeb, true, true)
	require.NoError(t, err)
	return row
}

// instructionEvents 取属主事件流里的 instruction.updated 事件。
func (h *harness) instructionEvents(t *testing.T, userID string) []model.UserEvent {
	t.Helper()
	rows, err := h.Feed.Since(context.Background(), userID, 0, 100)
	require.NoError(t, err)
	out := make([]model.UserEvent, 0, len(rows))
	for _, row := range rows {
		if row.Type == string(model.UserEventInstructionUpdated) {
			out = append(out, row)
		}
	}
	return out
}
