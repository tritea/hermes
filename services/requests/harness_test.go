package requests_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"path/filepath"
	"sync"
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
	"git.podcode.net/podcode/hermes/pkg/migrate"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	repository "git.podcode.net/podcode/hermes/repository"
	"git.podcode.net/podcode/hermes/repository/codec"
	requestrepo "git.podcode.net/podcode/hermes/repository/request"
	userrepo "git.podcode.net/podcode/hermes/repository/user"
	userfeedrepo "git.podcode.net/podcode/hermes/repository/userfeed"
	servicesrequests "git.podcode.net/podcode/hermes/services/requests"
	servicesuserfeed "git.podcode.net/podcode/hermes/services/userfeed"
)

// harness 是请求协调用例的宿主：真实仓储 + 假时钟 + 真总线。
type harness struct {
	DB      *gorm.DB
	Clock   *clock.Fake
	Bus     *realtime.Bus
	Svc     *servicesrequests.Service
	Store   *requestrepo.Store
	Feed    *servicesuserfeed.Service
	Notif   *fakeEnqueuer
	UserID  string
	TokenID string
}

// fakeEnqueuer 记录通知入队调用：请求创建时断言 grace 与临近超时两条。
type fakeEnqueuer struct {
	mu        sync.Mutex
	requests  []enqueueCall
	nearCalls []enqueueCall
}

// enqueueCall 是一次入队的记录。
type enqueueCall struct {
	RequestID string
	NotBefore time.Time
}

func (f *fakeEnqueuer) EnqueueRequestNotification(_ context.Context, _ string, requestID string, notBefore time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, enqueueCall{RequestID: requestID, NotBefore: notBefore})
	return nil
}

func (f *fakeEnqueuer) EnqueueNearTimeoutNotification(_ context.Context, _ string, requestID string, notBefore time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nearCalls = append(f.nearCalls, enqueueCall{RequestID: requestID, NotBefore: notBefore})
	return nil
}

func start(t *testing.T, mutators ...func(*config.Config)) *harness {
	t.Helper()
	fake := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "requests-svc.db"))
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

	cfg := config.Config{}
	cfg.Hooks.GraceSeconds = 15
	cfg.Hooks.WaitSeconds = 300
	cfg.Hooks.MaxHoldsPerToken = 10
	cfg.Hooks.MaxHoldsPerUser = 30
	cfg.Hooks.MaxHoldsGlobal = 2000
	for _, m := range mutators {
		m(&cfg)
	}
	h := &harness{DB: db, Clock: fake, Bus: realtime.NewBus(),
		Notif: &fakeEnqueuer{}, UserID: newID(), TokenID: newID()}
	seedSettings(t, db, h.UserID, fake.Now())
	keys, err := crypto.NewKeyring(map[string]string{"k1": base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))}, "k1")
	require.NoError(t, err)
	requestStore, err := requestrepo.NewStore(db, codec.New(keys))
	require.NoError(t, err)
	h.Store = requestStore
	tx := repository.NewTxRunner(db)
	h.Feed = servicesuserfeed.New(servicesuserfeed.Config{
		Clock: fake, Tx: tx, Events: userfeedrepo.NewStore(db), Bus: h.Bus})
	h.Svc = servicesrequests.New(servicesrequests.Config{
		Clock:         fake,
		Store:         h.Store,
		Settings:      userrepo.NewStore(db),
		Bus:           h.Bus,
		Hooks:         cfg.Hooks,
		Feed:          h.Feed,
		Notifications: h.Notif,
	})
	return h
}

// seedSettings 种一行默认设置：等待参数按用户设置读取。
func seedSettings(t *testing.T, db *gorm.DB, userID string, now time.Time) {
	t.Helper()
	st := model.UserSettings{
		UserID: userID, GraceSeconds: 15, WaitSeconds: 300,
		PresenceSeconds: 300, FollowupSeconds: 60,
		InstructionTTLHours: 72, Locale: "zh-CN",
		UpdatedAt: now, CreatedAt: now,
	}
	require.NoError(t, db.Create(&st).Error)
}

func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}

// bashPayload 构造一条 Bash 的 PermissionRequest 载荷。
func bashPayload(cmd string) model.PermissionRequestPayload {
	return model.PermissionRequestPayload{
		SessionID: "sess-1", CWD: "/x/hermes", ToolName: "Bash",
		ToolInput: []byte(fmt.Sprintf(`{"command":%q,"description":"运行测试"}`, cmd)),
	}
}

// awaitInput 构造挂起输入。
func (h *harness) awaitInput(sessionID string) servicesrequests.AwaitInput {
	return servicesrequests.AwaitInput{
		UserID: h.UserID, APITokenID: h.TokenID, ClaudeSessionID: sessionID,
		Payload: bashPayload("npm test"),
	}
}

// awaitInBackground 在后台跑 AwaitPermission，返回结果通道与 ctx 取消函数。
func (h *harness) awaitInBackground(sessionID string) (chan servicesrequests.AwaitResult, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan servicesrequests.AwaitResult, 1)
	go func() {
		res, err := h.Svc.AwaitPermission(ctx, h.awaitInput(sessionID))
		if err != nil {
			close(done)
			return
		}
		done <- res
	}()
	return done, cancel
}

// waitForPending 轮询到该会话出现 pending 请求行（创建完成即可决策）。
func (h *harness) waitForPending(t *testing.T, sessionID string) model.Request {
	t.Helper()
	var row model.Request
	require.Eventually(t, func() bool {
		return h.DB.Where("claude_session_id = ? AND status = ?", sessionID, model.RequestStatusPending).
			First(&row).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "pending 请求行必须出现")
	return row
}

// requireAllow 断言回应是同意形态。
func requireAllow(t *testing.T, res servicesrequests.AwaitResult) string {
	t.Helper()
	raw, err := model.EncodeHookResponse(res.Response)
	require.NoError(t, err)
	return string(raw)
}

// seedSessionRow 种一条会话行：视图查询要按 ID 关联会话摘要。
func seedSessionRow(t *testing.T, db *gorm.DB, id, userID string, now time.Time) {
	t.Helper()
	tok := model.APIToken{ID: "tok-1", UserID: userID, Name: "工作笔记本",
		PublicID: "seedpublic12", SecretHash: []byte("x"), Purpose: model.APITokenPurposeHooks, CreatedAt: now}
	require.NoError(t, db.Create(&tok).Error)
	sess := model.ClaudeSession{
		ID: id, UserID: userID, APITokenID: "tok-1", SessionKey: id,
		State: model.ClaudeSessionStateWaiting, ProjectName: "hermes", CWD: "/x/hermes",
		LastEventAt: &now, FirstSeenAt: now, CreatedAt: now,
	}
	require.NoError(t, db.Create(&sess).Error)
}
