package turns_test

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
	"git.podcode.net/podcode/hermes/pkg/config"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	repository "git.podcode.net/podcode/hermes/repository"
	"git.podcode.net/podcode/hermes/repository/codec"
	instructionrepo "git.podcode.net/podcode/hermes/repository/instruction"
	noticerepo "git.podcode.net/podcode/hermes/repository/notice"
	outboxrepo "git.podcode.net/podcode/hermes/repository/outbox"
	sessionrepo "git.podcode.net/podcode/hermes/repository/session"
	userrepo "git.podcode.net/podcode/hermes/repository/user"
	userfeedrepo "git.podcode.net/podcode/hermes/repository/userfeed"
	servicesinstructions "git.podcode.net/podcode/hermes/services/instructions"
	servicesnotices "git.podcode.net/podcode/hermes/services/notices"
	servicesnotify "git.podcode.net/podcode/hermes/services/notify"
	servicesturns "git.podcode.net/podcode/hermes/services/turns"
	servicesuserfeed "git.podcode.net/podcode/hermes/services/userfeed"
)

// okMail 是记录型邮件渠道：入队时渠道必须是“已配置”的，发送不在本包
// 用例的断言范围。
type okMail struct{}

func (okMail) Send(context.Context, mail.Message) error { return nil }

// harness 是 turns 用例的宿主：真实仓储 + 假时钟 + 一条播种的用户。
type harness struct {
	DB           *gorm.DB
	Clock        *clock.Fake
	Svc          *servicesturns.Service
	Sessions     *sessionrepo.Store
	Instructions *servicesinstructions.Service
	Notices      *servicesnotices.Service
	Notify       *servicesnotify.Service
	Bus          *realtime.Bus
	Feed         *servicesuserfeed.Service
	UserID       string
}

// testHooks 是部署默认值：通知宽限 15 秒（与 §6 一致）。
func testHooks() config.HooksConfig {
	return config.HooksConfig{GraceSeconds: 15}
}

func newTestCodec(t *testing.T) *codec.Codec {
	t.Helper()
	master := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	keys, err := crypto.NewKeyring(map[string]string{"k1": master}, "k1")
	require.NoError(t, err)
	return codec.New(keys)
}

// start 起一个全量宿主：指令队列、提醒域与总线都接上。
func start(t *testing.T) *harness {
	t.Helper()
	return startWith(t, nil)
}

// startWith 允许覆盖装配：settings 传 nil 表示服务读不到设置（按部署
// 默认值兜底的用例用）；hooks 覆盖部署默认值。
func startWith(t *testing.T, mutate func(cfg *servicesturns.Config, h *harness)) *harness {
	t.Helper()
	fake := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "turns.db"))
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

	// 播种用户与默认设置（注册路径创建的默认行同款）。
	userID := newTurnID()
	now := fake.Now()
	users := userrepo.NewStore(db)
	require.NoError(t, users.CreateUser(context.Background(), &model.User{
		ID: userID, Email: "turns@example.com", PasswordHash: "x",
		Role: model.UserRoleUser, Status: model.UserStatusActive,
		CreatedAt: now, UpdatedAt: now,
	}))
	require.NoError(t, users.CreateSettings(context.Background(), &model.UserSettings{
		UserID: userID, NotifyEmail: true, NotifyHourlyCap: 30,
		GraceSeconds: 15, WaitSeconds: 300,
		DenyMessage: "", InstructionTTLHours: 72, Locale: "zh-CN",
		UpdatedAt: now, CreatedAt: now,
	}))

	h := &harness{DB: db, Clock: fake, UserID: userID}
	tx := repository.NewTxRunner(db)
	bus := realtime.NewBus()
	h.Bus = bus
	h.Feed = servicesuserfeed.New(servicesuserfeed.Config{
		Clock: fake, Tx: tx, Events: userfeedrepo.NewStore(db), Bus: bus})
	instructionsStore, err := instructionrepo.NewStore(db, newTestCodec(t))
	require.NoError(t, err)
	h.Sessions = sessionrepo.NewStore(db)
	h.Instructions = servicesinstructions.New(servicesinstructions.Config{
		Clock: fake, Tx: tx, Store: instructionsStore,
		Sessions: h.Sessions, Feed: h.Feed, Bus: bus})
	noticeStore, err := noticerepo.NewStore(db, newTestCodec(t))
	require.NoError(t, err)
	// 通知域接上真实出站表：值守 Stop 的 not_before 与取消要能落到行上。
	notifySvc := servicesnotify.New(servicesnotify.Config{
		Clock: fake, Outbox: outboxrepo.NewStore(db), Settings: users,
		Mail: okMail{}, Log: nil,
	})
	h.Notify = notifySvc
	h.Notices = servicesnotices.New(servicesnotices.Config{
		Clock: fake, Tx: tx, Store: noticeStore, Feed: h.Feed, Bus: bus,
		Notifications: notifySvc})
	cfg := servicesturns.Config{
		Clock:        fake,
		Sessions:     h.Sessions,
		Settings:     users,
		Instructions: h.Instructions,
		Notices:      h.Notices,
		Bus:          bus,
		Hooks:        testHooks(),
	}
	if mutate != nil {
		mutate(&cfg, h)
	}
	h.Svc = servicesturns.New(cfg)
	return h
}

func newTurnID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}
