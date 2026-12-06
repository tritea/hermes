package ingest_test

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
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	repository "git.podcode.net/podcode/hermes/repository"
	apitokenrepo "git.podcode.net/podcode/hermes/repository/apitoken"
	"git.podcode.net/podcode/hermes/repository/codec"
	hookeventrepo "git.podcode.net/podcode/hermes/repository/hookevent"
	instructionrepo "git.podcode.net/podcode/hermes/repository/instruction"
	noticerepo "git.podcode.net/podcode/hermes/repository/notice"
	outboxrepo "git.podcode.net/podcode/hermes/repository/outbox"
	pendingrequestrepo "git.podcode.net/podcode/hermes/repository/pendingrequest"
	sessionrepo "git.podcode.net/podcode/hermes/repository/session"
	userrepo "git.podcode.net/podcode/hermes/repository/user"
	userfeedrepo "git.podcode.net/podcode/hermes/repository/userfeed"
	servicesingest "git.podcode.net/podcode/hermes/services/ingest"
	servicesinstructions "git.podcode.net/podcode/hermes/services/instructions"
	servicesnotices "git.podcode.net/podcode/hermes/services/notices"
	servicesnotify "git.podcode.net/podcode/hermes/services/notify"
	servicesturns "git.podcode.net/podcode/hermes/services/turns"
	servicesuserfeed "git.podcode.net/podcode/hermes/services/userfeed"
)

// okMail 是记录型邮件渠道：值守提醒的通知入队需要渠道已配置。
type okMail struct{}

func (okMail) Send(context.Context, mail.Message) error { return nil }

// harness 是 ingest 用例的宿主：真实仓储 + 假时钟 + 一条播种的 Token。
type harness struct {
	DB    *gorm.DB
	Clock *clock.Fake
	Svc   *servicesingest.Service
	Token model.APIToken
	Plain string
	// startFull 才填的字段：指令服务与属主 ID（票 10 送达路径用例用）。
	Instructions *servicesinstructions.Service
	UserID       string
	// startFull 才填的字段：提醒域服务与出站仓储（票 P2-02 的提醒分支用）。
	Notices *servicesnotices.Service
	// noticeStore 是解密读取提醒行的仓储（正文按记录加密，票 15）。
	NoticeStore *noticerepo.Store
}

func start(t *testing.T) *harness {
	t.Helper()
	return startWith(t, nil, nil)
}

// startWith 允许注入降级实现：sessions 或 events 传 nil 用真实仓储，
// 传 fake 则替换（失败退回的用例用）。
func startWith(t *testing.T, sessions servicesingest.SessionStore, events servicesingest.HookEventStore) *harness {
	t.Helper()
	fake := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "ingest.db"))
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

	// 播种一个有效用户与一条 Token：鉴权在传输层，服务直接拿记录。
	tokens := apitokenrepo.NewStore(db)
	_, plain := seedToken(t, db, tokens, fake)
	tok, err := tokens.GetAPITokenByPublicID(context.Background(), plain[len("hermes_"):][:12])
	require.NoError(t, err)

	if sessions == nil {
		sessions = sessionrepo.NewStore(db)
	}
	if events == nil {
		events = hookeventrepo.NewStore(db)
	}
	svc := servicesingest.New(servicesingest.Config{
		Clock:    fake,
		Sessions: sessions,
		Events:   events,
	})
	return &harness{DB: db, Clock: fake, Svc: svc, Token: *tok, Plain: plain}
}

// startFull 是带指令队列的宿主：真实仓储 + 指令服务 + 提醒域 + 通知域 +
// turns 编排（票 10 的送达路径与票 02 的值守 Stop 路径都用）。
func startFull(t *testing.T) *harness {
	t.Helper()
	h := startWith(t, nil, nil)
	now := h.Clock.Now()
	require.NoError(t, userrepo.NewStore(h.DB).CreateSettings(context.Background(), &model.UserSettings{
		UserID: h.Token.UserID, NotifyEmail: true, NotifyHourlyCap: 30,
		GraceSeconds: 15, WaitSeconds: 300,
		InstructionTTLHours: 72, Locale: "zh-CN", UpdatedAt: now, CreatedAt: now,
	}))
	tx := repository.NewTxRunner(h.DB)
	bus := realtime.NewBus()
	feed := servicesuserfeed.New(servicesuserfeed.Config{Clock: h.Clock, Tx: tx,
		Events: userfeedrepo.NewStore(h.DB), Bus: bus})
	instructions, err := instructionrepo.NewStore(h.DB, newTestCodec())
	require.NoError(t, err)
	instructionsSvc := servicesinstructions.New(servicesinstructions.Config{
		Clock: h.Clock, Tx: tx,
		Store:    instructions,
		Sessions: sessionrepo.NewStore(h.DB),
		Feed:     feed,
		Bus:      bus,
	})
	noticeStore, err := noticerepo.NewStore(h.DB, newTestCodec())
	require.NoError(t, err)
	notifySvc := servicesnotify.New(servicesnotify.Config{
		Clock: h.Clock, Outbox: outboxrepo.NewStore(h.DB),
		Settings: userrepo.NewStore(h.DB), Mail: okMail{},
	})
	noticesSvc := servicesnotices.New(servicesnotices.Config{
		Clock: h.Clock, Tx: tx, Store: noticeStore, Feed: feed, Bus: bus,
		Notifications: notifySvc,
		Pending:       pendingrequestrepo.NewStore(h.DB)})
	turnsSvc := servicesturns.New(servicesturns.Config{
		Clock:        h.Clock,
		Sessions:     sessionrepo.NewStore(h.DB),
		Settings:     userrepo.NewStore(h.DB),
		Instructions: instructionsSvc,
		Notices:      noticesSvc,
		Bus:          bus,
		Hooks:        config.HooksConfig{GraceSeconds: 15},
	})
	h.Svc = servicesingest.New(servicesingest.Config{
		Clock:        h.Clock,
		Sessions:     sessionrepo.NewStore(h.DB),
		Events:       hookeventrepo.NewStore(h.DB),
		Instructions: instructionsSvc,
		Turns:        turnsSvc,
		Notices:      noticesSvc,
	})
	h.Instructions = instructionsSvc
	h.UserID = h.Token.UserID
	h.Notices = noticesSvc
	h.NoticeStore = noticeStore
	return h
}

// newTestCodec 返回绑定确定测试主密钥的加解密 codec（票 15 起 Body 按记录
// 加密，仓储不允许无密钥构造）。
func newTestCodec() *codec.Codec {
	master := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	keys, err := crypto.NewKeyring(map[string]string{"k1": master}, "k1")
	if err != nil {
		panic(err)
	}
	return codec.New(keys)
}

// submit 上报一次本地提交提示词，返回回应原文与入口记录。
func (h *harness) submit(t *testing.T, sessionKey string) (string, model.HookEvent) {
	t.Helper()
	body := `{"session_id":"` + sessionKey + `","cwd":"/home/x/demo"}`
	resp, rec, err := h.Svc.Ingest(ctxIP(), h.report("user-prompt-submit", []byte(body)))
	require.NoError(t, err)
	encoded, err := model.EncodeHookResponse(resp)
	require.NoError(t, err)
	return string(encoded), rec
}

// enqueue 经指令服务下一条指令（先登记会话：第一次 submit 建 session_key
// 对应的会话行）。
// enqueuePromptOnly 下一条只在"下次提交提示词"送达的指令（ADR-0008）。
func (h *harness) enqueuePromptOnly(t *testing.T, sessionKey, body string) *model.Instruction {
	t.Helper()
	var sess model.ClaudeSession
	require.NoError(t, h.DB.Where("session_key = ?", sessionKey).First(&sess).Error)
	row, err := h.Instructions.CreateWithDelivery(context.Background(), h.Token.UserID, sess.ID, body, model.InstructionViaWeb, false, true)
	require.NoError(t, err)
	return row
}

func (h *harness) enqueue(t *testing.T, sessionKey, body string) *model.Instruction {
	t.Helper()
	var sess model.ClaudeSession
	require.NoError(t, h.DB.Where("session_key = ?", sessionKey).First(&sess).Error)
	row, err := h.Instructions.CreateWithDelivery(context.Background(), h.Token.UserID, sess.ID, body, model.InstructionViaWeb, true, true)
	require.NoError(t, err)
	return row
}

// queuedInstructions 取一个会话仍是 queued 的指令数。
func (h *harness) queuedInstructions(t *testing.T, sessionKey string) int {
	t.Helper()
	var count int64
	require.NoError(t, h.DB.Model(&model.Instruction{}).
		Joins("JOIN claude_sessions ON claude_sessions.id = instructions.claude_session_id").
		Where("claude_sessions.session_key = ? AND instructions.status = ?", sessionKey, model.InstructionStatusQueued).
		Count(&count).Error)
	return int(count)
}

// deliveredInstruction 取一个会话唯一的指令行（单指令用例的断言帮手）。
func (h *harness) deliveredInstruction(t *testing.T, sessionKey string) model.Instruction {
	t.Helper()
	var row model.Instruction
	require.NoError(t, h.DB.Model(&model.Instruction{}).
		Joins("JOIN claude_sessions ON claude_sessions.id = instructions.claude_session_id").
		Where("claude_sessions.session_key = ?", sessionKey).
		Order("instructions.created_at ASC").
		First(&row).Error)
	return row
}

// seedToken 直接种一个用户与一条 Token（绕开创建守卫与审计）。
func seedToken(t *testing.T, db *gorm.DB, tokens *apitokenrepo.Store, fake *clock.Fake) (string, string) {
	t.Helper()
	now := fake.Now()
	userID := newID()
	u := &model.User{ID: userID, Email: "ingest@example.com", PasswordHash: "x",
		Role: model.UserRoleUser, Status: model.UserStatusActive, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, db.Create(u).Error)
	plain, publicID, secretHash, err := crypto.NewAPIToken()
	require.NoError(t, err)
	tok := &model.APIToken{ID: newID(), UserID: userID, Name: "本机", PublicID: publicID,
		SecretHash: secretHash, Purpose: model.APITokenPurposeHooks, CreatedAt: now}
	require.NoError(t, tokens.CreateAPIToken(context.Background(), tok))
	return userID, plain
}

// report 构造一次上报输入。
func (h *harness) report(eventPath string, body []byte) servicesingest.Input {
	return servicesingest.Input{
		EventPath: eventPath,
		Body:      body,
		Token:     h.Token,
		RequestID: "req-" + newID(),
	}
}

func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}

// ctxIP 是带客户端地址的 context（服务层约定从 context 取元数据）。
func ctxIP() context.Context {
	return contextx.WithIP(context.Background(), "1.2.3.4")
}
