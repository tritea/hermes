// agent_messages 仓储的用例（票 01）：每会话 seq 分配、文本记录级加密、
// 属主隔离与分页读取。真实数据库 + 假时钟 + 测试密钥 codec。
package agentmessage_test

import (
	"context"
	"encoding/base64"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	agentmessagerepo "git.podcode.net/podcode/hermes/repository/agentmessage"
	"git.podcode.net/podcode/hermes/repository/codec"
)

// testMasterKey 是本包用例的确定测试主密钥：只为测试生成，禁止用于生产。
var testMasterKey = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))

// harness 是仓储用例的宿主。
type harness struct {
	T     *testing.T
	DB    *gorm.DB
	Clock *clock.Fake
	Store *agentmessagerepo.Store
	UserA string
	UserB string
}

func start(t *testing.T) *harness {
	t.Helper()
	fake := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "agentmsg.db"))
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

	keys, err := crypto.NewKeyring(map[string]string{"k1": testMasterKey}, "k1")
	require.NoError(t, err)
	store, err := agentmessagerepo.NewStore(db, codec.New(keys))
	require.NoError(t, err)
	h := &harness{T: t, DB: db, Clock: fake, Store: store}

	// 两个属主与各自的会话行：仓储的属主条件要跨这两个用户断言。
	h.UserA = h.seedUser("a@example.com")
	h.UserB = h.seedUser("b@example.com")
	h.seedSession(h.UserA, "sess-a", "sess-a")
	h.seedSession(h.UserB, "sess-b", "sess-b")
	return h
}

// seedUser 直接播种一个用户行（仓储用例不需要走注册流程），返回属主 ID。
func (h *harness) seedUser(email string) string {
	h.T.Helper()
	now := h.Clock.Now()
	u := &model.User{
		ID:           uuid.NewString(),
		Email:        email,
		PasswordHash: "$argon2id$placeholder",
		Role:         model.UserRoleUser,
		Status:       model.UserStatusActive,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	require.NoError(h.T, h.DB.Create(u).Error)
	settings := &model.UserSettings{
		UserID:    u.ID,
		Locale:    "zh-CN",
		CreatedAt: now,
		UpdatedAt: now,
	}
	require.NoError(h.T, h.DB.Create(settings).Error)
	return u.ID
}

// seedSession 播种一条会话行：rowID 与 session_key 同值，便于对照。
func (h *harness) seedSession(userID, rowID, sessionKey string) {
	h.T.Helper()
	now := h.Clock.Now()
	sess := &model.ClaudeSession{
		ID:          rowID,
		UserID:      userID,
		APITokenID:  uuid.NewString(),
		SessionKey:  sessionKey,
		State:       model.ClaudeSessionStateRunning,
		FirstSeenAt: now,
		CreatedAt:   now,
	}
	require.NoError(h.T, h.DB.Create(sess).Error)
}

// appendMsg 构造一条待追加的消息（seq 由服务端分配，输入恒为 0）。
func appendMsg(role, text string) model.AgentMessage {
	return model.AgentMessage{
		Role:        role,
		ContentType: model.AgentMessageContentTypeText,
		Text:        []byte(text),
	}
}

func TestAppendMessages_AssignsSeqPerSessionAndEncryptsText(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	// 第一批两条：seq 从 1 连续分配；密文与明文不同（加密落地）。
	first, err := h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		appendMsg(model.AgentMessageRoleUser, "你好，代理"),
		appendMsg(model.AgentMessageRoleAssistant, "你好，我能帮你什么？"),
	})
	require.NoError(t, err)
	require.Len(t, first, 2)
	assert.Equal(t, int64(1), first[0].Seq)
	assert.Equal(t, int64(2), first[1].Seq)
	assert.Equal(t, "你好，代理", string(first[0].Text), "返回值带解密文本")

	// 第二批一条：接着分配，不同会话互不影响。
	second, err := h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		appendMsg(model.AgentMessageRoleUser, "继续"),
	})
	require.NoError(t, err)
	require.Len(t, second, 1)
	assert.Equal(t, int64(3), second[0].Seq)

	// 另一会话独立从 1 起号。
	other, err := h.Store.AppendMessages(ctx, h.UserB, "sess-b", []model.AgentMessage{
		appendMsg(model.AgentMessageRoleSystem, "系统提示"),
	})
	require.NoError(t, err)
	require.Len(t, other, 1)
	assert.Equal(t, int64(1), other[0].Seq)

	// 库里是密文：找一行断言它不是明文。
	var raw model.AgentMessage
	require.NoError(t, h.DB.Where("claude_session_id = ? AND seq = ?", "sess-a", int64(1)).First(&raw).Error)
	assert.NotEqual(t, "你好，代理", string(raw.Text))
	assert.NotEmpty(t, raw.Text)
}

func TestAppendMessages_RejectsForeignOrUnknownSession(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	// 不属于该用户的会话不能追加（属主条件，ADR-0006）。
	_, err := h.Store.AppendMessages(ctx, h.UserA, "sess-b", []model.AgentMessage{appendMsg("user", "x")})
	require.ErrorIs(t, err, model.ErrNotFound)

	// 不存在的会话同样拒绝。
	_, err = h.Store.AppendMessages(ctx, h.UserA, "nope", []model.AgentMessage{appendMsg("user", "x")})
	require.ErrorIs(t, err, model.ErrNotFound)
}

func TestAppendMessages_EmptyTextStoredAsNull(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	rows, err := h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		appendMsg(model.AgentMessageRoleUser, ""),
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Empty(t, rows[0].Text, "空文本按“没有值”处理（codec 契约）")
}

// TestLastUserMessageAt 一轮结束提醒的在场判定（票 14）：取该会话最后一条
// role=user 消息的时间；没有 user 消息返回 (nil, nil)——调用方按“宁多勿漏”
// 创建提醒（后台触发的会话没有 user 消息也提醒）；会话不存在/非属主按
// ErrNotFound（与 Append/LatestAssistantText/List 同一属主条件）。
func TestLastUserMessageAt(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	// 空会话：没有 user 消息 → (nil, nil)。
	at, err := h.Store.LastUserMessageAt(ctx, h.UserA, "sess-a")
	require.NoError(t, err)
	assert.Nil(t, at, "没有 user 消息返回 nil，不是错误")

	// 追加 user + assistant：取 seq 最大的 user 消息时间。同一批里 assistant
	// 夹在两条 user 中间，证明取的是“最后一条 user”（seq 最大），而不是
	// 最后一条消息；时间戳显式给出，断言取的是消息行自己的 created_at。
	base := h.Clock.Now()
	_, err = h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText, Text: []byte("帮我看看"), CreatedAt: base},
		{Role: model.AgentMessageRoleAssistant, ContentType: model.AgentMessageContentTypeText, Text: []byte("好的"), CreatedAt: base.Add(time.Minute)},
		{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText, Text: []byte("继续"), CreatedAt: base.Add(2 * time.Minute)},
	})
	require.NoError(t, err)
	at, err = h.Store.LastUserMessageAt(ctx, h.UserA, "sess-a")
	require.NoError(t, err)
	require.NotNil(t, at)
	assert.Equal(t, base.Add(2*time.Minute), *at, "取 seq 最大的 user 消息行的 created_at")

	// 属主隔离：别人的会话与不存在的会话都按 ErrNotFound。
	_, err = h.Store.LastUserMessageAt(ctx, h.UserB, "sess-a")
	require.ErrorIs(t, err, model.ErrNotFound)
	_, err = h.Store.LastUserMessageAt(ctx, h.UserA, "ghost")
	require.ErrorIs(t, err, model.ErrNotFound)
}

// TestLatestAssistantText 一轮结束提醒的正文来源（票 06）：取该会话
// seq 最大的 assistant 消息并解密；没有消息或没有 assistant 消息返回空串；
// 会话不存在/非属主按 ErrNotFound（与 Append/List 同一属主条件）。
func TestLatestAssistantText(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	// 空会话：没有消息返回空串（提醒正文为空，不是错误）。
	text, err := h.Store.LatestAssistantText(ctx, h.UserA, "sess-a")

	// 只有 user 消息：没有 assistant 文本可引用。
	_, err = h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		appendMsg(model.AgentMessageRoleUser, "帮我看看"),
	})
	require.NoError(t, err)
	text, err = h.Store.LatestAssistantText(ctx, h.UserA, "sess-a")
	require.NoError(t, err)
	assert.Empty(t, text)

	// 追加两条 assistant：取 seq 最大的那条（读后解密）。
	_, err = h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		appendMsg(model.AgentMessageRoleAssistant, "旧的回复"),
		appendMsg(model.AgentMessageRoleUser, "继续"),
		appendMsg(model.AgentMessageRoleAssistant, "最新的回复"),
	})
	require.NoError(t, err)
	text, err = h.Store.LatestAssistantText(ctx, h.UserA, "sess-a")
	require.NoError(t, err)
	assert.Equal(t, "最新的回复", text)

	// 属主隔离：别人的会话与不存在的会话都按 ErrNotFound。
	_, err = h.Store.LatestAssistantText(ctx, h.UserB, "sess-a")
	require.ErrorIs(t, err, model.ErrNotFound)
	_, err = h.Store.LatestAssistantText(ctx, h.UserA, "ghost")
	require.ErrorIs(t, err, model.ErrNotFound)
}

func TestListMessagesBySession_PagingAscendingAndOwnership(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		_, err := h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
			appendMsg(model.AgentMessageRoleUser, "消息一"), appendMsg(model.AgentMessageRoleAssistant, "回答二"),
		})
		require.NoError(t, err)
	}

	// 第一页：after=0 limit=2 → seq 1、2，还有更多。
	page, hasMore, err := h.Store.ListMessagesBySession(ctx, h.UserA, "sess-a", 0, 2)
	require.NoError(t, err)
	assert.True(t, hasMore)
	require.Len(t, page, 2)
	assert.Equal(t, int64(1), page[0].Seq)
	assert.Equal(t, int64(2), page[1].Seq)
	assert.Equal(t, "消息一", string(page[0].Text))

	// 中间页。
	page, hasMore, err = h.Store.ListMessagesBySession(ctx, h.UserA, "sess-a", 2, 2)
	require.NoError(t, err)
	assert.True(t, hasMore)
	require.Len(t, page, 2)
	assert.Equal(t, int64(3), page[0].Seq)

	// 最后一页：has_more=false。
	page, hasMore, err = h.Store.ListMessagesBySession(ctx, h.UserA, "sess-a", 5, 2)
	require.NoError(t, err)
	assert.False(t, hasMore)
	require.Len(t, page, 1)
	assert.Equal(t, int64(6), page[0].Seq)

	// 越过末尾：空页。
	page, hasMore, err = h.Store.ListMessagesBySession(ctx, h.UserA, "sess-a", 6, 2)
	require.NoError(t, err)
	assert.False(t, hasMore)
	assert.Empty(t, page)

	// 别人的会话读不到（404 语义在服务层包，仓储返回 ErrNotFound）。
	_, _, err = h.Store.ListMessagesBySession(ctx, h.UserB, "sess-a", 0, 2)
	require.ErrorIs(t, err, model.ErrNotFound)
	_, _, err = h.Store.ListMessagesBySession(ctx, h.UserB, "ghost", 0, 2)
	require.ErrorIs(t, err, model.ErrNotFound)
}
