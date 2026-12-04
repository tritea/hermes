package request_test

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
	"git.podcode.net/podcode/hermes/repository/codec"
	requestrepo "git.podcode.net/podcode/hermes/repository/request"
)

// testMasterKey 是本包用例的确定测试主密钥：只为测试生成，禁止用于生产。
var testMasterKey = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))

// newTestCodec 返回绑定单密钥表（编号 k1）的 codec。
func newTestCodec(t *testing.T) *codec.Codec {
	t.Helper()
	keys, err := crypto.NewKeyring(map[string]string{"k1": testMasterKey}, "k1")
	require.NoError(t, err)
	return codec.New(keys)
}

// harness 是请求仓储用例的宿主：真实数据库 + 假时钟 + 加解密 codec。
type harness struct {
	DB    *gorm.DB
	Clock *clock.Fake
	Codec *codec.Codec
	Store *requestrepo.Store
	UserA string
	UserB string
}

func start(t *testing.T) *harness {
	t.Helper()
	fake := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "request.db"))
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
	c := newTestCodec(t)
	store, err := requestrepo.NewStore(db, c)
	require.NoError(t, err)
	return &harness{DB: db, Clock: fake, Codec: c, Store: store,
		UserA: newID(), UserB: newID()}
}

func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}

// seedRequest 直接种一条请求行：正文先经 codec 加密（直接落库的行
// 也要是密文，与生产写入路径同一份加密约定）。
func (h *harness) seedRequest(t *testing.T, userID, sessionID, status string) model.Request {
	t.Helper()
	now := h.Clock.Now()
	req := model.Request{
		ID: newID(), UserID: userID, ClaudeSessionID: sessionID,
		Kind: model.RequestKindPermission, Status: status,
		HookEvent: model.HookEventPermissionRequest,
		ToolName:  "Bash", Summary: "npm test",
		Content:   []byte(`{"command":"npm test"}`),
		WaitUntil: &now, CreatedAt: now,
	}
	blob, err := h.Codec.SealRequestsContent(userID, req.ID, req.Content)
	require.NoError(t, err)
	req.Content = blob
	require.NoError(t, h.DB.Create(&req).Error)
	return req
}

// seedSession 种一条会话行与一条 Token 行（视图查询用）。
func (h *harness) seedSession(t *testing.T, userID, tokenID, sessionKey string) model.ClaudeSession {
	now := h.Clock.Now()
	sess := model.ClaudeSession{
		ID: newID(), UserID: userID, APITokenID: tokenID,
		SessionKey: sessionKey, State: model.ClaudeSessionStateWaiting,
		ProjectName: "hermes", CWD: `/x/hermes`,
		LastEventAt: &now, FirstSeenAt: now, CreatedAt: now,
	}
	require.NoError(t, h.DB.Create(&sess).Error)
	tok := model.APIToken{ID: tokenID, UserID: userID, Name: "工作笔记本",
		PublicID: newID()[:12], SecretHash: []byte("x"), Purpose: model.APITokenPurposeHooks, CreatedAt: now}
	require.NoError(t, h.DB.Create(&tok).Error)
	return sess
}

// TestCreateAndGetOwnerScoped 创建与按属主读取；非属主查不到。
func TestCreateAndGetOwnerScoped(t *testing.T) {
	h := start(t)
	sess := h.seedSession(t, h.UserA, newID(), "s1")
	req := h.seedRequest(t, h.UserA, sess.ID, model.RequestStatusPending)

	got, err := h.Store.GetRequestByID(context.Background(), h.UserA, req.ID)
	require.NoError(t, err)
	assert.Equal(t, req.ID, got.ID)
	assert.Equal(t, model.RequestStatusPending, got.Status)

	_, err = h.Store.GetRequestByID(context.Background(), h.UserB, req.ID)
	assert.ErrorIs(t, err, model.ErrNotFound, "非属主一律查不到")
	_, err = h.Store.GetRequestByID(context.Background(), h.UserA, "missing")
	assert.ErrorIs(t, err, model.ErrNotFound)
}

// TestTransitionConditional 带条件转换：pending 才能转，先到先得；
// 转换携带决策与回应字段（system-design 2.1）。
func TestTransitionConditional(t *testing.T) {
	h := start(t)
	sess := h.seedSession(t, h.UserA, newID(), "s1")
	req := h.seedRequest(t, h.UserA, sess.ID, model.RequestStatusPending)
	ctx := context.Background()
	now := h.Clock.Now()

	ok, err := h.Store.TransitionRequest(ctx, h.UserA, req.ID, model.RequestStatusPending, model.RequestPatch{
		Status: model.RequestStatusApproved, DecidedAt: &now,
		DecisionType: model.DecisionTypeAllow, DecisionVia: model.DecisionViaWeb,
		RespondedAt: &now, ResponseStatus: model.ResponseStatusSent,
	})
	require.NoError(t, err)
	assert.True(t, ok, "pending → approved 应命中")

	// 第二次从 pending 转换命中 0 行：终态不可再变。
	ok, err = h.Store.TransitionRequest(ctx, h.UserA, req.ID, model.RequestStatusPending, model.RequestPatch{
		Status: model.RequestStatusDenied,
	})
	require.NoError(t, err)
	assert.False(t, ok, "终态之后的转换必须失败")

	// 非属主转换同样命中 0 行。
	ok, err = h.Store.TransitionRequest(ctx, h.UserB, req.ID, model.RequestStatusPending, model.RequestPatch{
		Status: model.RequestStatusDenied,
	})
	require.NoError(t, err)
	assert.False(t, ok)

	// 空 patch 被拒绝。
	_, err = h.Store.TransitionRequest(ctx, h.UserA, req.ID, model.RequestStatusApproved, model.RequestPatch{})
	require.Error(t, err)
}

// TestExpirePendingBySession 同会话 pending 全部转 client_gone，返回 ID。
func TestExpirePendingBySession(t *testing.T) {
	h := start(t)
	sess := h.seedSession(t, h.UserA, newID(), "s1")
	p1 := h.seedRequest(t, h.UserA, sess.ID, model.RequestStatusPending)
	p2 := h.seedRequest(t, h.UserA, sess.ID, model.RequestStatusPending)
	done := h.seedRequest(t, h.UserA, sess.ID, model.RequestStatusApproved)
	other := h.seedRequest(t, h.UserA, newID(), model.RequestStatusPending) // 另一会话

	ids, err := h.Store.ExpirePendingBySession(context.Background(), h.UserA, sess.ID, model.RequestStatusClientGone)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{p1.ID, p2.ID}, ids)

	for _, id := range []string{p1.ID, p2.ID} {
		var row model.Request
		require.NoError(t, h.DB.Where("id = ?", id).First(&row).Error)
		assert.Equal(t, model.RequestStatusClientGone, row.Status)
	}
	var doneRow model.Request
	require.NoError(t, h.DB.Where("id = ?", done.ID).First(&doneRow).Error)
	assert.Equal(t, model.RequestStatusApproved, doneRow.Status, "终态不受影响")
	var otherRow model.Request
	require.NoError(t, h.DB.Where("id = ?", other.ID).First(&otherRow).Error)
	assert.Equal(t, model.RequestStatusPending, otherRow.Status, "其它会话不受影响")
}

// TestAbandonAllPending 启动接缝：遗留 pending 全部转 abandoned，
// 回应记 none。
func TestAbandonAllPending(t *testing.T) {
	h := start(t)
	sess := h.seedSession(t, h.UserA, newID(), "s1")
	p := h.seedRequest(t, h.UserA, sess.ID, model.RequestStatusPending)
	h.seedRequest(t, h.UserA, sess.ID, model.RequestStatusDenied)

	n, err := h.Store.AbandonAllPending(context.Background(), h.Clock.Now())
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	var row model.Request
	require.NoError(t, h.DB.Where("id = ?", p.ID).First(&row).Error)
	assert.Equal(t, model.RequestStatusAbandoned, row.Status)
	assert.Equal(t, model.ResponseStatusNone, row.ResponseStatus)
}

// TestRequestViews 视图查询：详情带上会话与 Token 摘要；列表分页与
// pending 过滤。
func TestRequestViews(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	tokenID := newID()
	sess := h.seedSession(t, h.UserA, tokenID, "s1")
	req := h.seedRequest(t, h.UserA, sess.ID, model.RequestStatusPending)
	h.seedRequest(t, h.UserA, sess.ID, model.RequestStatusExpired)

	view, err := h.Store.GetRequestViewByID(ctx, h.UserA, req.ID)
	require.NoError(t, err)
	assert.Equal(t, sess.ID, view.SessionID)
	assert.Equal(t, "hermes", view.ProjectName)
	assert.Equal(t, model.ClaudeSessionStateWaiting, view.SessionState)
	assert.Equal(t, "工作笔记本", view.TokenName)

	_, err = h.Store.GetRequestViewByID(ctx, h.UserB, req.ID)
	assert.ErrorIs(t, err, model.ErrNotFound)

	views, total, err := h.Store.ListRequestViewsByUser(ctx, h.UserA, true, 1, 20)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total, "pending 过滤只剩一条")
	require.Len(t, views, 1)

	views, total, err = h.Store.ListRequestViewsByUser(ctx, h.UserA, false, 1, 1)
	require.NoError(t, err)
	assert.Equal(t, int64(2), total, "all 过滤共两条")
	assert.Len(t, views, 1, "limit=1 只返回一页")
}

// TestCreateAndViewsViaStore 创建路径与视图分页的第二页（补存储层覆盖）。
func TestCreateAndViewsViaStore(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	tokenID := newID()
	sess := h.seedSession(t, h.UserA, tokenID, "s-page")
	req := &model.Request{
		ID: newID(), UserID: h.UserA, ClaudeSessionID: sess.ID,
		Kind: model.RequestKindQuestion, Status: model.RequestStatusPending,
		HookEvent: model.HookEventPermissionRequest, ToolName: "AskUserQuestion",
		Summary: "Q?", Content: []byte(`{"questions":[]}`),
		RiskFlags: []string{}, CreatedAt: h.Clock.Now(),
	}
	require.NoError(t, h.Store.CreateRequest(ctx, req))

	// 三页规模：再种两行，limit=1 翻页。
	h.seedRequest(t, h.UserA, sess.ID, model.RequestStatusExpired)
	h.seedRequest(t, h.UserA, sess.ID, model.RequestStatusDenied)
	page1, total, err := h.Store.ListRequestViewsByUser(ctx, h.UserA, false, 1, 1)
	require.NoError(t, err)
	assert.Equal(t, int64(3), total)
	require.Len(t, page1, 1)
	page3, _, err := h.Store.ListRequestViewsByUser(ctx, h.UserA, false, 3, 1)
	require.NoError(t, err)
	require.Len(t, page3, 1)
	assert.NotEqual(t, page1[0].Request.ID, page3[0].Request.ID, "第三页是不同的行")

	// 越界页返回空。
	page9, _, err := h.Store.ListRequestViewsByUser(ctx, h.UserA, false, 9, 1)
	require.NoError(t, err)
	assert.Empty(t, page9)

	// 会话行缺失时视图 404（数据完整性兜底）。
	orphan := h.seedRequest(t, h.UserA, "ghost-session", model.RequestStatusPending)
	_, err = h.Store.GetRequestViewByID(ctx, h.UserA, orphan.ID)
	assert.ErrorIs(t, err, model.ErrNotFound)
}

// TestStoredBytesAreCiphertext（票 15 落库断言，存储层）：经仓储写入
// content 与决策附言/答案后，直接查库的三个列都是密文——不含明文、带
// 布局头（版本字节与 keyID）；按属主读回的是明文。
func TestStoredBytesAreCiphertext(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	tokenID := newID()
	sess := h.seedSession(t, h.UserA, tokenID, "s1")

	// 创建路径：正文加密落库。
	req := &model.Request{
		ID: newID(), UserID: h.UserA, ClaudeSessionID: sess.ID,
		Kind: model.RequestKindPermission, Status: model.RequestStatusPending,
		HookEvent: model.HookEventPermissionRequest, ToolName: "Bash",
		Summary: "rm", Content: []byte(`{"command":"rm -rf /tmp/secret"}`),
		CreatedAt: h.Clock.Now(),
	}
	require.NoError(t, h.Store.CreateRequest(ctx, req))

	var rawContent []byte
	require.NoError(t, h.DB.Raw("SELECT content FROM requests WHERE id = ?", req.ID).Row().Scan(&rawContent))
	require.NotEmpty(t, rawContent)
	assert.NotContains(t, string(rawContent), "rm -rf", "列里不能有明文片段")
	require.GreaterOrEqual(t, len(rawContent), 2)
	assert.Equal(t, byte(1), rawContent[0], "版本字节为 1")
	idLen := int(rawContent[1])
	assert.Equal(t, "k1", string(rawContent[2:2+idLen]), "keyID 进布局头")

	// 决策路径：附言与答案加密落库。
	now := h.Clock.Now()
	ok, err := h.Store.TransitionRequest(ctx, h.UserA, req.ID, model.RequestStatusPending, model.RequestPatch{
		Status: model.RequestStatusDenied, DecidedAt: &now,
		DecisionType: model.DecisionTypeDeny, DecisionVia: model.DecisionViaWeb,
		DecisionMessage: []byte("不要在共享目录里 rm -rf"),
		Answers:         []byte(`{"用哪个端口?":"8080"}`),
	})
	require.NoError(t, err)
	require.True(t, ok)

	var rawMessage, rawAnswers []byte
	require.NoError(t, h.DB.Raw("SELECT decision_message FROM requests WHERE id = ?", req.ID).Row().Scan(&rawMessage))
	require.NoError(t, h.DB.Raw("SELECT answers FROM requests WHERE id = ?", req.ID).Row().Scan(&rawAnswers))
	assert.NotContains(t, string(rawMessage), "共享目录", "附言列不能有明文片段")
	assert.NotContains(t, string(rawAnswers), "8080", "答案列不能有明文片段")

	// 读路径：三个列都是明文。
	got, err := h.Store.GetRequestByID(ctx, h.UserA, req.ID)
	require.NoError(t, err)
	assert.Equal(t, `{"command":"rm -rf /tmp/secret"}`, string(got.Content))
	assert.Equal(t, "不要在共享目录里 rm -rf", string(got.DecisionMessage))
	assert.Equal(t, `{"用哪个端口?":"8080"}`, string(got.Answers))

	// 视图路径同样解密。
	view, err := h.Store.GetRequestViewByID(ctx, h.UserA, req.ID)
	require.NoError(t, err)
	assert.Equal(t, `{"command":"rm -rf /tmp/secret"}`, string(view.Request.Content))
}

// TestAbandonStalePending（票 15 的 2 分钟兜底清理）：wait_until 已过去
// 超过 2 分钟的 pending 才转 abandoned；刚过期的留给持有它的调用先处理。
func TestAbandonStalePending(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	sess := h.seedSession(t, h.UserA, newID(), "s1")

	stale := h.seedRequest(t, h.UserA, sess.ID, model.RequestStatusPending)
	fresh := h.seedRequest(t, h.UserA, sess.ID, model.RequestStatusPending)
	done := h.seedRequest(t, h.UserA, sess.ID, model.RequestStatusApproved)
	// stale 已过期 3 分钟，fresh 刚过期 1 分钟。
	require.NoError(t, h.DB.Model(&model.Request{}).Where("id = ?", stale.ID).
		Update("wait_until", h.Clock.Now().Add(-3*time.Minute)).Error)
	require.NoError(t, h.DB.Model(&model.Request{}).Where("id = ?", fresh.ID).
		Update("wait_until", h.Clock.Now().Add(-1*time.Minute)).Error)

	n, err := h.Store.AbandonStalePending(ctx, h.Clock.Now(), 2*time.Minute)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n, "只有过期超过 2 分钟的 pending 被标走")

	var staleRow, freshRow, doneRow model.Request
	require.NoError(t, h.DB.Where("id = ?", stale.ID).First(&staleRow).Error)
	assert.Equal(t, model.RequestStatusAbandoned, staleRow.Status)
	assert.Equal(t, model.ResponseStatusNone, staleRow.ResponseStatus)
	require.NoError(t, h.DB.Where("id = ?", fresh.ID).First(&freshRow).Error)
	assert.Equal(t, model.RequestStatusPending, freshRow.Status, "刚过期的留给调用先处理")
	require.NoError(t, h.DB.Where("id = ?", done.ID).First(&doneRow).Error)
	assert.Equal(t, model.RequestStatusApproved, doneRow.Status, "终态不动")

	// 无 NULL wait_until 的行：NULL 不命中。
	require.NoError(t, h.DB.Model(&model.Request{}).Where("id = ?", fresh.ID).
		Update("wait_until", nil).Error)
	n, err = h.Store.AbandonStalePending(ctx, h.Clock.Now(), 2*time.Minute)
	require.NoError(t, err)
	assert.Equal(t, int64(0), n, "wait_until 为 NULL 的行不参与兜底清理")
}
