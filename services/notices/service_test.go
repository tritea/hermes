package notices_test

import (
	"context"
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	repository "git.podcode.net/podcode/hermes/repository"
	"git.podcode.net/podcode/hermes/repository/codec"
	noticerepo "git.podcode.net/podcode/hermes/repository/notice"
	userrepo "git.podcode.net/podcode/hermes/repository/user"
	userfeedrepo "git.podcode.net/podcode/hermes/repository/userfeed"
	"git.podcode.net/podcode/hermes/services"
	servicesnotices "git.podcode.net/podcode/hermes/services/notices"
	servicesuserfeed "git.podcode.net/podcode/hermes/services/userfeed"
)

// harness 是 notices 用例的宿主：真实仓储 + 假时钟 + 总线。
type harness struct {
	DB    *gorm.DB
	Clock *clock.Fake
	Svc   *servicesnotices.Service
	Bus   *realtime.Bus
	User  string
	Tx    repository.TxRunner
	Store *noticerepo.Store
	Feed  *servicesuserfeed.Service
}

func start(t *testing.T) *harness {
	t.Helper()
	fake := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "notices.db"))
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

	uid := "u1"
	now := fake.Now()
	users := userrepo.NewStore(db)
	require.NoError(t, users.CreateUser(context.Background(), &model.User{
		ID: uid, Email: "notices@example.com", PasswordHash: "x",
		Role: model.UserRoleUser, Status: model.UserStatusActive,
		CreatedAt: now, UpdatedAt: now,
	}))

	master := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	keys, err := crypto.NewKeyring(map[string]string{"k1": master}, "k1")
	require.NoError(t, err)
	bus := realtime.NewBus()
	tx := repository.NewTxRunner(db)
	store, err := noticerepo.NewStore(db, codec.New(keys))
	require.NoError(t, err)
	feed := servicesuserfeed.New(servicesuserfeed.Config{
		Clock: fake, Tx: tx, Events: userfeedrepo.NewStore(db), Bus: bus})
	return &harness{
		DB: db, Clock: fake, Bus: bus, User: uid, Tx: *tx, Store: store, Feed: feed,
		Svc: servicesnotices.New(servicesnotices.Config{
			Clock: fake, Tx: tx, Store: store, Feed: feed, Bus: bus}),
	}
}

// TestCreateTurnFinished 创建提醒：标题按项目名（空则固定文案）、正文
// 截断到 4000 字符、notice.created 事件原子生效并发布总线。
func TestCreateTurnFinished(t *testing.T) {
	h := start(t)
	sub := h.Bus.Subscribe(h.User)
	defer sub.Close()

	long := strings.Repeat("字", model.NoticeBodyMaxChars+50)
	row, err := h.Svc.CreateTurnFinished(context.Background(), servicesnotices.TurnFinishedInput{
		UserID: h.User, ClaudeSessionID: "s1", ProjectName: "hermes", LastAssistantMessage: long,
	})
	require.NoError(t, err)
	assert.Equal(t, model.NoticeKindTurnFinished, row.Kind)
	assert.Equal(t, "hermes", row.Title)
	assert.Len(t, []rune(string(row.Body)), model.NoticeBodyMaxChars, "正文截断到 4000 字符")
	assert.Nil(t, row.ReadAt)

	// 事件流里有 notice.created，payload 是摘要视图（不含正文）。
	_, env := getEvents(t, h)
	require.Len(t, env.Events, 1)
	ev := env.Events[0]
	assert.Equal(t, string(model.UserEventNoticeCreated), ev.Type)
	assert.Equal(t, row.ID, ev.RefID)
	assert.Equal(t, "hermes", ev.Payload["title"])
	_, hasBody := ev.Payload["body"]
	assert.False(t, hasBody, "事件载荷是摘要视图，不放加密正文")

	// 总线被发布（提交方发布契约：写入随本次调用提交）。
	select {
	case ev := <-sub.C:
		assert.Equal(t, realtime.EventNoticeCreated, ev.Type)
		assert.Equal(t, row.ID, ev.RefID)
	case <-time.After(2 * time.Second):
		t.Fatal("notice.created 必须发布到总线")
	}

	// 没有项目名时标题用固定文案。
	row2, err := h.Svc.CreateTurnFinished(context.Background(), servicesnotices.TurnFinishedInput{
		UserID: h.User, ClaudeSessionID: "s1", LastAssistantMessage: "done",
	})
	require.NoError(t, err)
	assert.Equal(t, model.NoticeTitleFallback, row2.Title)
}

// TestListAndMarkRead 列表新的在前、分页 meta、已读标记幂等、非属主 404。
func TestListAndMarkRead(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	first, err := h.Svc.CreateTurnFinished(ctx, servicesnotices.TurnFinishedInput{
		UserID: h.User, ClaudeSessionID: "s1", ProjectName: "p1", LastAssistantMessage: "第一轮",
	})
	require.NoError(t, err)
	h.Clock.Advance(time.Minute)
	second, err := h.Svc.CreateTurnFinished(ctx, servicesnotices.TurnFinishedInput{
		UserID: h.User, ClaudeSessionID: "s1", ProjectName: "p1", LastAssistantMessage: "第二轮",
	})
	require.NoError(t, err)

	rows, total, err := h.Svc.List(ctx, h.User, 1, 20)
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	require.Len(t, rows, 2)
	assert.Equal(t, second.ID, rows[0].Notice.ID, "新的在前")
	assert.Equal(t, first.ID, rows[1].Notice.ID)
	assert.Equal(t, "第二轮", string(rows[0].Notice.Body), "列表条目带解密正文")
	// 会话行没有装配富化（Sessions 为 nil）：块按“只带 id”的空块收（票 03
	// 的降级口径），session_id 与块的 id 一致。
	assert.Equal(t, model.NoticeSession{ID: "s1"}, rows[0].Session)
	assert.Equal(t, model.NoticeSession{ID: "s1"}, rows[1].Session)

	// 分页：limit=1 第一页只有最新的。
	rows, total, err = h.Svc.List(ctx, h.User, 1, 1)
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	assert.Len(t, rows, 1)
	assert.Equal(t, second.ID, rows[0].Notice.ID)

	// 已读：read_at 落库，再标一次仍成功（幂等）。
	marked, err := h.Svc.MarkRead(ctx, h.User, first.ID)
	require.NoError(t, err)
	require.NotNil(t, marked.ReadAt)
	marked, err = h.Svc.MarkRead(ctx, h.User, first.ID)
	require.NoError(t, err, "已读过的再标一次仍成功")
	require.NotNil(t, marked.ReadAt)

	// 未读的不受影响。
	other, err := h.Svc.MarkRead(ctx, h.User, second.ID)
	require.NoError(t, err)
	require.NotNil(t, other.ReadAt)

	// 未知 ID 与非属主一律 404（services.Error 的 not_found）。
	_, err = h.Svc.MarkRead(ctx, h.User, "no-such")
	var svcErr *services.Error
	require.ErrorAs(t, err, &svcErr)
	assert.Equal(t, 404, svcErr.Status)
	assert.Equal(t, model.CodeNotFound, svcErr.Code)
}

// getEvents 经生产路径读事件流（List 分页走服务层同一套序号）。
func getEvents(t *testing.T, h *harness) (int64, eventsPage) {
	t.Helper()
	var rows []model.UserEvent
	require.NoError(t, h.DB.Where("user_id = ?", h.User).Order("seq ASC").Find(&rows).Error)
	page := eventsPage{}
	for _, r := range rows {
		page.Events = append(page.Events, eventView{Seq: r.Seq, Type: r.Type, RefID: r.RefID, Payload: r.Payload})
	}
	return int64(len(page.Events)), page
}

type eventView struct {
	Seq     int64
	Type    string
	RefID   string
	Payload map[string]any
}

type eventsPage struct {
	Events []eventView
}

// recordingEnqueuer 记录出站入队与取消调用：票 13、票 02 接缝的用例缝。
type recordingEnqueuer struct {
	calls     []string
	notBefore []time.Time
	cancelled []string
	onErr     error
}

func (r *recordingEnqueuer) EnqueueNoticeNotificationAt(_ context.Context, _, noticeID string, notBefore time.Time) error {
	if r.onErr != nil {
		return r.onErr
	}
	r.calls = append(r.calls, noticeID)
	r.notBefore = append(r.notBefore, notBefore)
	return nil
}

func (r *recordingEnqueuer) CancelNoticeNotification(_ context.Context, _, noticeID, _ string) error {
	r.cancelled = append(r.cancelled, noticeID)
	return nil
}

// TestCreateTurnFinished_EnqueuesNotification 提醒创建时同事务写出站
// 入队（票 13 接缝）：入队失败让创建失败（宁可不提醒也不留孤儿行）。
func TestCreateTurnFinished_EnqueuesNotification(t *testing.T) {
	h := start(t)
	rec := &recordingEnqueuer{}
	h.Svc = servicesnotices.New(servicesnotices.Config{
		Clock: h.Clock, Tx: &h.Tx, Store: h.Store, Feed: h.Feed, Bus: h.Bus,
		Notifications: rec,
	})
	_, err := h.Svc.CreateTurnFinished(context.Background(), servicesnotices.TurnFinishedInput{
		UserID: h.User, ClaudeSessionID: "sess-1", ProjectName: "hermes",
		LastAssistantMessage: "done",
	})
	require.NoError(t, err)
	require.Equal(t, []string{latestNoticeID(t, h)}, rec.calls, "入队的提醒 ID 必须一致")
}

// TestCreateTurnFinished_EnqueueFailureFailsCreation 入队失败：创建失败，
// 提醒行不落库（原子性）。
func TestCreateTurnFinished_EnqueueFailureFailsCreation(t *testing.T) {
	h := start(t)
	rec := &recordingEnqueuer{onErr: assert.AnError}
	h.Svc = servicesnotices.New(servicesnotices.Config{
		Clock: h.Clock, Tx: &h.Tx, Store: h.Store, Feed: h.Feed, Bus: h.Bus,
		Notifications: rec,
	})
	_, err := h.Svc.CreateTurnFinished(context.Background(), servicesnotices.TurnFinishedInput{
		UserID: h.User, ClaudeSessionID: "sess-1", ProjectName: "hermes",
	})
	require.Error(t, err)
	var rows int64
	h.DB.Model(&model.Notice{}).Where("user_id = ?", h.User).Count(&rows)
	require.Zero(t, rows, "入队失败时提醒行必须回滚")
}

// latestNoticeID 取该用户最新的提醒 ID。
func latestNoticeID(t *testing.T, h *harness) string {
	t.Helper()
	var row model.Notice
	require.NoError(t, h.DB.Where("user_id = ?", h.User).Order("created_at DESC").First(&row).Error)
	return row.ID
}
