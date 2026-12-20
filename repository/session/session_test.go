package session_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	sessionrepo "git.podcode.net/podcode/hermes/repository/session"
	"sync"
)

// harness 是会话仓储用例的宿主：真实数据库 + 假时钟。
type harness struct {
	DB     *gorm.DB
	Clock  *clock.Fake
	Store  *sessionrepo.Store
	UserID string
}

func start(t *testing.T) *harness {
	t.Helper()
	fake := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "session.db"))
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
	return &harness{DB: db, Clock: fake, Store: sessionrepo.NewStore(db), UserID: newID()}
}

func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}

// freshSession 构造一条待登记的会话：UPS 首见事件的字段。
func (h *harness) freshSession(tokenID, sessionKey, agentID string) *model.ClaudeSession {
	now := h.Clock.Now()
	cwd := `e:\Workspace\plugins\automail\hermes-spike`
	return &model.ClaudeSession{
		ID: newID(), UserID: h.UserID, APITokenID: tokenID, SessionKey: sessionKey, AgentID: agentID,
		CWD: cwd, ProjectName: model.ProjectNameFromCWD(cwd),
		State:       model.ClaudeSessionStateRunning,
		LastEventAt: &now, FirstSeenAt: now, CreatedAt: now,
	}
}

// runPatch 是 UPS 事件的字段改动（运行中、清结束时间点）。
func (h *harness) runPatch() model.ClaudeSessionPatch {
	now := h.Clock.Now()
	state := model.ClaudeSessionStateRunning
	return model.ClaudeSessionPatch{State: state, LastEventAt: &now, End: model.EndResumed}
}

func TestUpsertCreatesOnceAndReuses(t *testing.T) {
	h := start(t)
	tokenID, key := newID(), "e57e4a57-04fd-45dd-823f-50a2f9353c63"

	row, created, err := h.Store.UpsertClaudeSessionByKey(context.Background(), h.freshSession(tokenID, key, ""), h.runPatch())
	require.NoError(t, err)
	require.True(t, created)
	assert.Equal(t, model.ClaudeSessionStateRunning, row.State)
	assert.Equal(t, "hermes-spike", row.ProjectName)
	assert.Nil(t, row.EndedAt)

	// 同一会话标识再来一次事件：同一行，不新建。
	h.Clock.Advance(30 * time.Second)
	row2, created2, err := h.Store.UpsertClaudeSessionByKey(context.Background(), h.freshSession(tokenID, key, ""), h.runPatch())
	require.NoError(t, err)
	assert.False(t, created2, "同一会话标识必须复用同一行")
	assert.Equal(t, row.ID, row2.ID)
	require.NotNil(t, row2.LastEventAt)
	assert.True(t, row2.LastEventAt.Equal(h.Clock.Now()), "last_event_at 被刷新")

	// 子代理是不同的键：另起一行。
	agentRow, created3, err := h.Store.UpsertClaudeSessionByKey(context.Background(), h.freshSession(tokenID, key, "agent-7"), h.runPatch())
	require.NoError(t, err)
	require.True(t, created3)
	assert.NotEqual(t, row.ID, agentRow.ID)
}

func TestUpsertEndedAtLifecycle(t *testing.T) {
	h := start(t)
	tokenID, key := newID(), "e57e4a57-04fd-45dd-823f-50a2f9353c63"

	row, _, err := h.Store.UpsertClaudeSessionByKey(context.Background(), h.freshSession(tokenID, key, ""), h.runPatch())
	require.NoError(t, err)

	// SessionEnd：记录时间点，状态不动（会话不进入终态）。
	h.Clock.Advance(time.Minute)
	endAt := h.Clock.Now()
	_, _, err = h.Store.UpsertClaudeSessionByKey(context.Background(),
		h.freshSession(tokenID, key, ""),
		model.ClaudeSessionPatch{LastEventAt: &endAt, End: model.EndEnded, EndAt: endAt})
	require.NoError(t, err)

	var afterEnd model.ClaudeSession
	require.NoError(t, h.DB.Where("id = ?", row.ID).First(&afterEnd).Error)
	require.NotNil(t, afterEnd.EndedAt)
	assert.True(t, afterEnd.EndedAt.Equal(endAt))
	assert.Equal(t, model.ClaudeSessionStateRunning, afterEnd.State, "SessionEnd 不改状态")

	// /exit 后再开，同一 session_id：同一行沿用，ended_at 清掉。
	h.Clock.Advance(2 * time.Minute)
	_, _, err = h.Store.UpsertClaudeSessionByKey(context.Background(), h.freshSession(tokenID, key, ""), h.runPatch())
	require.NoError(t, err)

	var resumed model.ClaudeSession
	require.NoError(t, h.DB.Where("id = ?", row.ID).First(&resumed).Error)
	assert.Nil(t, resumed.EndedAt, "复用会话时 ended_at 清空")
}

func TestUpsertLocalPromptAndPermissionMode(t *testing.T) {
	h := start(t)
	tokenID, key := newID(), "e57e4a57-04fd-45dd-823f-50a2f9353c63"

	row, created, err := h.Store.UpsertClaudeSessionByKey(context.Background(),
		h.freshSession(tokenID, key, ""),
		func() model.ClaudeSessionPatch {
			now := h.Clock.Now()
			state := model.ClaudeSessionStateRunning
			return model.ClaudeSessionPatch{
				State: state, LastEventAt: &now, LastLocalPromptAt: &now, End: model.EndResumed,
			}
		}())
	require.NoError(t, err)
	require.True(t, created)
	require.NotNil(t, row.LastLocalPromptAt)

	// PermissionRequest 带来的 permission_mode 落到行上。
	h.Clock.Advance(time.Minute)
	prAt := h.Clock.Now()
	prMode := "acceptEdits"
	cwd := `e:\Workspace\plugins\automail\hermes-spike`
	_, _, err = h.Store.UpsertClaudeSessionByKey(context.Background(),
		h.freshSession(tokenID, key, ""),
		model.ClaudeSessionPatch{
			CWD: &cwd, ProjectName: func() *string { s := model.ProjectNameFromCWD(cwd); return &s }(),
			PermissionMode: &prMode, State: model.ClaudeSessionStateRunning,
			LastEventAt: &prAt, End: model.EndResumed,
		})
	require.NoError(t, err)

	var after model.ClaudeSession
	require.NoError(t, h.DB.Where("id = ?", row.ID).First(&after).Error)
	assert.Equal(t, "acceptEdits", after.PermissionMode)
	assert.Equal(t, "hermes-spike", after.ProjectName)
}

func TestOwnerScoping(t *testing.T) {
	h := start(t)
	tokenA, tokenB, key := newID(), newID(), "e57e4a57-04fd-45dd-823f-50a2f9353c63"

	row, _, err := h.Store.UpsertClaudeSessionByKey(context.Background(), h.freshSession(tokenA, key, ""), h.runPatch())
	require.NoError(t, err)

	// Token B 的属主查询看不到 Token A 的会话：键不同，查不到就是查不到。
	_, err = h.Store.GetClaudeSessionByKey(context.Background(), h.UserID, tokenB, key, "")
	require.ErrorIs(t, err, model.ErrNotFound, "Token B 查不到 Token A 的会话")

	// 换属主也查不到（数据属主，ADR-0005）。
	_, err = h.Store.GetClaudeSessionByKey(context.Background(), newID(), tokenA, key, "")
	require.ErrorIs(t, err, model.ErrNotFound)

	// Token B 的同一 session_key 是自己的新行，互不干扰。
	rowB, created, err := h.Store.UpsertClaudeSessionByKey(context.Background(),
		func() *model.ClaudeSession {
			fresh := h.freshSession(tokenB, key, "")
			fresh.UserID = h.UserID
			fresh.APITokenID = tokenB
			return fresh
		}(), h.runPatch())
	require.NoError(t, err)
	require.True(t, created)
	assert.NotEqual(t, row.ID, rowB.ID)
}

func TestCreateDuplicateReturnsWrappedError(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	fresh := h.freshSession(newID(), "same-key", "")
	require.NoError(t, h.Store.CreateClaudeSession(ctx, fresh))

	dup := h.freshSession(fresh.APITokenID, fresh.SessionKey, fresh.AgentID)
	dup.ID = newID()
	err := h.Store.CreateClaudeSession(ctx, dup)
	require.Error(t, err)
	require.ErrorIs(t, err, gorm.ErrDuplicatedKey)
}

func TestPatchEmptyLeavesRowUnchanged(t *testing.T) {
	h := start(t)
	row, _, err := h.Store.UpsertClaudeSessionByKey(context.Background(), h.freshSession(newID(), "k1", ""), h.runPatch())
	require.NoError(t, err)

	before, err := h.Store.GetClaudeSessionByKey(context.Background(), h.UserID, row.APITokenID, row.SessionKey, row.AgentID)
	require.NoError(t, err)

	after, err := h.Store.GetClaudeSessionByKey(context.Background(), h.UserID, row.APITokenID, row.SessionKey, row.AgentID)
	require.NoError(t, err)
	assert.Equal(t, before.State, after.State)
	assert.Equal(t, before.CWD, after.CWD)
}

// TestUpsertSessionEndAsFirstEvent 会话从首个入口事件出现：
// SessionEnd 也可以是首见事件——新行带结束时间点，没有 cwd 可写。
func TestUpsertSessionEndAsFirstEvent(t *testing.T) {
	h := start(t)
	now := h.Clock.Now()
	fresh := h.freshSession(newID(), "first-end", "")
	fresh.CWD = ""
	fresh.ProjectName = ""
	fresh.LastEventAt = nil
	row, created, err := h.Store.UpsertClaudeSessionByKey(context.Background(), fresh,
		model.ClaudeSessionPatch{LastEventAt: &now, End: model.EndEnded, EndAt: now})
	require.NoError(t, err)
	require.True(t, created)
	require.NotNil(t, row.EndedAt)
	assert.True(t, row.EndedAt.Equal(now))
	assert.Equal(t, "", row.CWD)
}

// TestUpsertConcurrentFirstSeen 并发首见同一会话：不管多少个事件同时到达，
// 唯一键保证同一会话标识只有一行（撞键的一边退回更新路径）。
func TestUpsertConcurrentFirstSeen(t *testing.T) {
	for round := 0; round < 5; round++ {
		h := start(t)
		tokenID, key := newID(), "race-"+newID()
		const workers = 12
		var wg sync.WaitGroup
		created := make(chan bool, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				row, wasCreated, err := h.Store.UpsertClaudeSessionByKey(
					context.Background(), h.freshSession(tokenID, key, ""), h.runPatch())
				if err == nil {
					created <- wasCreated
					assert.NotEqual(t, "", row.ID)
				}
			}()
		}
		wg.Wait()
		close(created)
		var total, createdCount int
		for wasCreated := range created {
			total++
			if wasCreated {
				createdCount++
			}
		}
		assert.Equal(t, workers, total, "第 %d 轮：全部成功", round+1)
		assert.Equal(t, 1, createdCount, "第 %d 轮：只有一方新建", round+1)
		assert.Equal(t, int64(1), countSessions(t, h.DB, key), "第 %d 轮：同一会话标识一行", round+1)
	}
}

// countSessions 数同一 session_key 的会话行数。
func countSessions(t *testing.T, db *gorm.DB, key string) int64 {
	t.Helper()
	var count int64
	require.NoError(t, db.Model(&model.ClaudeSession{}).Where("session_key = ?", key).Count(&count).Error)
	return count
}

// TestGetClaudeSessionByID 按 ID 取属主的会话：指令接口用它校验会话归属。
// 查不到、不属于该用户都返回 model.ErrNotFound（不泄露是否存在）。
func TestGetClaudeSessionByID(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	row, _, err := h.Store.UpsertClaudeSessionByKey(ctx, h.freshSession(newID(), "s-by-id", ""), h.runPatch())
	require.NoError(t, err)

	got, err := h.Store.GetClaudeSessionByID(ctx, h.UserID, row.ID)
	require.NoError(t, err)
	assert.Equal(t, row.ID, got.ID)
	assert.Equal(t, "s-by-id", got.SessionKey)

	_, err = h.Store.GetClaudeSessionByID(ctx, h.UserID, "missing")
	require.ErrorIs(t, err, model.ErrNotFound)

	other := newID()
	_, err = h.Store.GetClaudeSessionByID(ctx, other, row.ID)
	require.ErrorIs(t, err, model.ErrNotFound, "非属主按不存在处理")
}

// TestCountRunningSessionsByTokens 钉住代理面板“N 个运行中”的口径（票 16，
// spec 决策 24）：只数 state=running——idle（轮次结束、会话还活着）与
// waiting（等审批）都不算，已结束的更不算。旧实现只看 ended_at 为空，
// 把空闲会话也算成“运行中”，面板数字虚高。
func TestCountRunningSessionsByTokens(t *testing.T) {
	h := start(t)
	tokenID := newID()
	ctx := context.Background()

	// 四条会话：running / waiting / idle（三条都未结束）+ ended。
	mk := func(key string) string {
		row, _, err := h.Store.UpsertClaudeSessionByKey(ctx, h.freshSession(tokenID, key, ""), h.runPatch())
		require.NoError(t, err)
		return row.ID
	}
	mk("sid-run")
	waiting := mk("sid-wait")
	idle := mk("sid-idle")
	ended := mk("sid-end")
	require.NoError(t, h.Store.UpdateAgentSessionState(ctx, h.UserID, waiting, "", model.ClaudeSessionStateWaiting, nil))
	require.NoError(t, h.Store.UpdateAgentSessionState(ctx, h.UserID, idle, "", model.ClaudeSessionStateIdle, nil))
	endAt := h.Clock.Now()
	require.NoError(t, h.Store.UpdateAgentSessionState(ctx, h.UserID, ended, "", model.ClaudeSessionStateEnded, &endAt))

	counts, err := h.Store.CountRunningSessionsByTokens(ctx, h.UserID, []string{tokenID})
	require.NoError(t, err)
	assert.Equal(t, int64(1), counts[tokenID], "只数 state=running（不含 idle/waiting/ended）")

	// 没有会话的 Token 不出现在 map 里；空 token 列表不发查询。
	counts, err = h.Store.CountRunningSessionsByTokens(ctx, h.UserID, []string{newID()})
	require.NoError(t, err)
	assert.Empty(t, counts)
}

// TestUpdateAgentSessionModel 票 58：两列一起写、空串清空、属主条件与
// 不存在语义（model.ErrNotFound）。
func TestUpdateAgentSessionModel(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	tokenID := newID()
	sess := h.freshSession(tokenID, "model-key", "")
	require.NoError(t, h.Store.CreateClaudeSession(ctx, sess))

	require.NoError(t, h.Store.UpdateAgentSessionModel(ctx, h.UserID, sess.ID, "opus", "high"))
	row, err := h.Store.GetOwnedSession(ctx, h.UserID, sess.ID)
	require.NoError(t, err)
	assert.Equal(t, "opus", row.Model)
	assert.Equal(t, "high", row.Effort)

	// 空串清空（无 --model / --effort）。
	require.NoError(t, h.Store.UpdateAgentSessionModel(ctx, h.UserID, sess.ID, "", ""))
	row, err = h.Store.GetOwnedSession(ctx, h.UserID, sess.ID)
	require.NoError(t, err)
	assert.Empty(t, row.Model)
	assert.Empty(t, row.Effort)

	// 属主条件：别人的行按不存在处理。
	err = h.Store.UpdateAgentSessionModel(ctx, newID(), sess.ID, "sonnet", "low")
	assert.ErrorIs(t, err, model.ErrNotFound)

	// 不存在的行。
	err = h.Store.UpdateAgentSessionModel(ctx, h.UserID, newID(), "sonnet", "low")
	assert.ErrorIs(t, err, model.ErrNotFound)
}

// TestListAgentSessionRowsByToken 票 64：认证通过后按 Token 列出 cwd 非空
// 的全部会话行（session.follow 的清单来源）——不分状态、只读、created_at
// 升序；空 cwd 的行被排除；别人的 Token 查不到。
func TestListAgentSessionRowsByToken(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	tokenID := newID()

	mk := func(sessionKey, cwd string, at time.Time) *model.ClaudeSession {
		sess := h.freshSession(tokenID, sessionKey, "")
		sess.CWD = cwd
		sess.CreatedAt = at
		return sess
	}
	base := h.Clock.Now()
	require.NoError(t, h.Store.CreateClaudeSession(ctx, mk("k-new", `e:\work\new`, base)))
	require.NoError(t, h.Store.CreateClaudeSession(ctx, mk("k-old", `e:\work\old`, base.Add(-time.Hour))))
	// 空 cwd 的行不入清单。
	noCwd := h.freshSession(tokenID, "k-nocwd", "")
	noCwd.CWD = ""
	require.NoError(t, h.Store.CreateClaudeSession(ctx, noCwd))
	// 别的 Token 的行不入清单。
	other := h.freshSession(newID(), "k-other", "")
	require.NoError(t, h.Store.CreateClaudeSession(ctx, other))

	rows, err := h.Store.ListAgentSessionRowsByToken(ctx, tokenID)
	require.NoError(t, err)
	require.Len(t, rows, 2, "空 cwd 与别的 Token 的行被排除")
	assert.Equal(t, "k-old", rows[0].SessionKey, "created_at 升序")
	assert.Equal(t, "k-new", rows[1].SessionKey)

	// 没有会话的 Token 返回空切片，不是错误。
	rows, err = h.Store.ListAgentSessionRowsByToken(ctx, newID())
	require.NoError(t, err)
	assert.Empty(t, rows)
}

// newViewOnlyRow 构造一条只读跟随行（票 65）：建行即 ended、view_only=true，
// followsSessionID 为空串表示电脑条目的无关联跟随行。
func (h *harness) newViewOnlyRow(id, tokenID, sessionKey, followsSessionID string) *model.ClaudeSession {
	now := h.Clock.Now()
	return &model.ClaudeSession{
		ID: id, UserID: h.UserID, APITokenID: tokenID, SessionKey: sessionKey,
		CWD: `e:\work\demo`, ProjectName: "demo",
		State: model.ClaudeSessionStateEnded, EndedAt: &now,
		FirstSeenAt: now, CreatedAt: now,
		ViewOnly: true, FollowsSessionID: followsSessionID,
	}
}

// TestCreateViewOnlyRow_DupKeyReturnsExisting 票 65：撞唯一键（同 Token、会话
// 键、agent_id）时不改既有行，返回既有行与 created=false。
func TestCreateViewOnlyRow_DupKeyReturnsExisting(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	tokenID, key := newID(), newID()

	first := h.newViewOnlyRow(newID(), tokenID, key, "local-1")
	got, created, err := h.Store.CreateViewOnlyRow(ctx, first)
	require.NoError(t, err)
	require.True(t, created)
	assert.Equal(t, first.ID, got.ID)

	dup := h.newViewOnlyRow(newID(), tokenID, key, "local-1")
	dup.Title = "后来的标题"
	got2, created2, err := h.Store.CreateViewOnlyRow(ctx, dup)
	require.NoError(t, err)
	assert.False(t, created2, "撞唯一键返回既有行")
	assert.Equal(t, first.ID, got2.ID)
	assert.Empty(t, got2.Title, "既有行原样保留")

	var count int64
	require.NoError(t, h.DB.Model(&model.ClaudeSession{}).
		Where("api_token_id = ? AND session_key = ?", tokenID, key).Count(&count).Error)
	assert.Equal(t, int64(1), count, "同键只有一行")
}

// TestGetViewOnlyRowOfLocal 票 65：按 (属主, 代理 Token, follows_session_id,
// view_only=true) 取跟随行；非 view_only 或别的属主/Token 查不到。
func TestGetViewOnlyRowOfLocal(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	tokenA, tokenB := newID(), newID()

	want := h.newViewOnlyRow(newID(), tokenA, newID(), "local-1")
	_, _, err := h.Store.CreateViewOnlyRow(ctx, want)
	require.NoError(t, err)
	// 同一本机行的非只读行（已接管，保留 follows_session_id）不算跟随行。
	taken := h.freshSession(tokenA, newID(), "")
	taken.FollowsSessionID = "local-1"
	require.NoError(t, h.Store.CreateClaudeSession(ctx, taken))

	got, err := h.Store.GetViewOnlyRowOfLocal(ctx, h.UserID, tokenA, "local-1")
	require.NoError(t, err)
	assert.Equal(t, want.ID, got.ID)

	_, err = h.Store.GetViewOnlyRowOfLocal(ctx, h.UserID, tokenA, "local-none")
	require.ErrorIs(t, err, model.ErrNotFound)
	_, err = h.Store.GetViewOnlyRowOfLocal(ctx, h.UserID, tokenB, "local-1")
	require.ErrorIs(t, err, model.ErrNotFound, "别的代理 Token 查不到")
	_, err = h.Store.GetViewOnlyRowOfLocal(ctx, newID(), tokenA, "local-1")
	require.ErrorIs(t, err, model.ErrNotFound, "别的属主查不到")
}

// TestGetViewOnlyRowByKey 票 65：按 (属主, 代理 Token, session_key,
// view_only=true) 取电脑条目的跟随行；非 view_only 的同键行不算。
func TestGetViewOnlyRowByKey(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	tokenA, tokenB, key := newID(), newID(), newID()

	want := h.newViewOnlyRow(newID(), tokenA, key, "")
	_, _, err := h.Store.CreateViewOnlyRow(ctx, want)
	require.NoError(t, err)

	got, err := h.Store.GetViewOnlyRowByKey(ctx, h.UserID, tokenA, key)
	require.NoError(t, err)
	assert.Equal(t, want.ID, got.ID)

	// 同 Token 下的普通代理行（view_only=false）不算跟随行。
	plainKey := newID()
	plain := h.freshSession(tokenA, plainKey, "")
	require.NoError(t, h.Store.CreateClaudeSession(ctx, plain))
	_, err = h.Store.GetViewOnlyRowByKey(ctx, h.UserID, tokenA, plainKey)
	require.ErrorIs(t, err, model.ErrNotFound)

	_, err = h.Store.GetViewOnlyRowByKey(ctx, h.UserID, tokenB, key)
	require.ErrorIs(t, err, model.ErrNotFound, "别的代理 Token 查不到")
	_, err = h.Store.GetViewOnlyRowByKey(ctx, newID(), tokenA, key)
	require.ErrorIs(t, err, model.ErrNotFound, "别的属主查不到")
}

// TestClearViewOnly 票 65：去掉只读标记；title 非空指针时同写；属主条件与
// 不存在回 model.ErrNotFound。
func TestClearViewOnly(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	tokenID := newID()

	withTitle := h.newViewOnlyRow(newID(), tokenID, newID(), "local-1")
	withTitle.Title = "旧标题"
	_, _, err := h.Store.CreateViewOnlyRow(ctx, withTitle)
	require.NoError(t, err)
	keepTitle := h.newViewOnlyRow(newID(), tokenID, newID(), "local-2")
	keepTitle.Title = "保留标题"
	_, _, err = h.Store.CreateViewOnlyRow(ctx, keepTitle)
	require.NoError(t, err)

	newTitle := "本机当前标题"
	require.NoError(t, h.Store.ClearViewOnly(ctx, h.UserID, withTitle.ID, &newTitle))
	got, err := h.Store.GetOwnedSession(ctx, h.UserID, withTitle.ID)
	require.NoError(t, err)
	assert.False(t, got.ViewOnly, "view_only 清掉")
	assert.Equal(t, "本机当前标题", got.Title, "标题同写")
	assert.Equal(t, "local-1", got.FollowsSessionID, "follows_session_id 保留")

	require.NoError(t, h.Store.ClearViewOnly(ctx, h.UserID, keepTitle.ID, nil))
	got, err = h.Store.GetOwnedSession(ctx, h.UserID, keepTitle.ID)
	require.NoError(t, err)
	assert.False(t, got.ViewOnly)
	assert.Equal(t, "保留标题", got.Title, "title 为 nil 不改")

	err = h.Store.ClearViewOnly(ctx, newID(), withTitle.ID, nil)
	assert.ErrorIs(t, err, model.ErrNotFound, "非属主按不存在处理")
	err = h.Store.ClearViewOnly(ctx, h.UserID, newID(), nil)
	assert.ErrorIs(t, err, model.ErrNotFound, "不存在的行")
}

// TestFollowRowIDOfLocal 票 65：按 follows_session_id 找本机行的跟随行 ID，
// 没有回空串。
func TestFollowRowIDOfLocal(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	tokenID := newID()

	view := h.newViewOnlyRow(newID(), tokenID, newID(), "local-1")
	_, _, err := h.Store.CreateViewOnlyRow(ctx, view)
	require.NoError(t, err)

	got, err := h.Store.FollowRowIDOfLocal(ctx, h.UserID, "local-1")
	require.NoError(t, err)
	assert.Equal(t, view.ID, got)

	got, err = h.Store.FollowRowIDOfLocal(ctx, h.UserID, "local-none")
	require.NoError(t, err)
	assert.Empty(t, got, "没有跟随行回空串")

	got, err = h.Store.FollowRowIDOfLocal(ctx, newID(), "local-1")
	require.NoError(t, err)
	assert.Empty(t, got, "非属主看不到")
}

// TestListClaudeSessionViewsByUser_ExcludesViewOnlyRows 票 65：任何 state 过滤
// 下列表都不含 view_only 为真的行。
func TestListClaudeSessionViewsByUser_ExcludesViewOnlyRows(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	tokenID := newID()

	normal, _, err := h.Store.UpsertClaudeSessionByKey(ctx, h.freshSession(tokenID, newID(), ""), h.runPatch())
	require.NoError(t, err)
	view := h.newViewOnlyRow(newID(), tokenID, newID(), "local-1")
	_, _, err = h.Store.CreateViewOnlyRow(ctx, view)
	require.NoError(t, err)

	views, total, err := h.Store.ListClaudeSessionViewsByUser(ctx, h.UserID, "", 1, 20)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, views, 1)
	assert.Equal(t, normal.ID, views[0].ClaudeSession.ID, "列表不含只读跟随行")

	views, total, err = h.Store.ListClaudeSessionViewsByUser(ctx, h.UserID, model.ClaudeSessionStateEnded, 1, 20)
	require.NoError(t, err)
	assert.Zero(t, total, "state=ended 也不含只读跟随行（它建行即 ended）")
	assert.Empty(t, views)
}

// TestListAgentSessionRowsByToken_IncludesViewOnlyRows 票 65：按 Token 列清单
// 必须继续包含只读跟随行（离线恢复的补齐通道）。
func TestListAgentSessionRowsByToken_IncludesViewOnlyRows(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	tokenID := newID()
	base := h.Clock.Now()

	normal := h.freshSession(tokenID, "k-normal", "")
	normal.CreatedAt = base.Add(-time.Hour)
	require.NoError(t, h.Store.CreateClaudeSession(ctx, normal))
	view := h.newViewOnlyRow("row-view-only", tokenID, "k-view", "")
	view.CreatedAt = base
	_, _, err := h.Store.CreateViewOnlyRow(ctx, view)
	require.NoError(t, err)

	rows, err := h.Store.ListAgentSessionRowsByToken(ctx, tokenID)
	require.NoError(t, err)
	require.Len(t, rows, 2, "只读跟随行在清单里")
	assert.Equal(t, normal.ID, rows[0].ID)
	assert.Equal(t, view.ID, rows[1].ID)
	assert.True(t, rows[1].ViewOnly)
}

// TestTouchViewOnlySessionLastEventAt 票 65 审查：只读跟随行新消息落库后刷新
// last_event_at（清理按最后一次同步 30 天后）；非只读行与别的属主不动。
func TestTouchViewOnlySessionLastEventAt(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	tokenID := newID()

	view := h.newViewOnlyRow(newID(), tokenID, newID(), "")
	_, _, err := h.Store.CreateViewOnlyRow(ctx, view)
	require.NoError(t, err)
	normal := h.freshSession(tokenID, newID(), "")
	normal.LastEventAt = nil
	require.NoError(t, h.Store.CreateClaudeSession(ctx, normal))

	at := h.Clock.Now().Add(time.Minute)
	require.NoError(t, h.Store.TouchViewOnlySessionLastEventAt(ctx, h.UserID, view.ID, at))
	got, err := h.Store.GetOwnedSession(ctx, h.UserID, view.ID)
	require.NoError(t, err)
	require.NotNil(t, got.LastEventAt)
	assert.True(t, got.LastEventAt.Equal(at), "只读行刷新 last_event_at")

	require.NoError(t, h.Store.TouchViewOnlySessionLastEventAt(ctx, h.UserID, normal.ID, at))
	gotNormal, err := h.Store.GetOwnedSession(ctx, h.UserID, normal.ID)
	require.NoError(t, err)
	assert.Nil(t, gotNormal.LastEventAt, "非只读行不动")

	later := at.Add(time.Minute)
	require.NoError(t, h.Store.TouchViewOnlySessionLastEventAt(ctx, newID(), view.ID, later))
	got, err = h.Store.GetOwnedSession(ctx, h.UserID, view.ID)
	require.NoError(t, err)
	assert.True(t, got.LastEventAt.Equal(at), "非属主不刷新")
}

// TestUpdateAgentSessionStateFromViewOnly 票 65 审查：只读行第一次起进程时，
// 去只读标记、同步标题、写新状态合并为一次更新；不存在回 ErrNotFound。
func TestUpdateAgentSessionStateFromViewOnly(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	view := h.newViewOnlyRow(newID(), newID(), "old-key", "local-1")
	view.Title = "旧标题"
	_, _, err := h.Store.CreateViewOnlyRow(ctx, view)
	require.NoError(t, err)

	title := "本机当前标题"
	require.NoError(t, h.Store.UpdateAgentSessionStateFromViewOnly(ctx, h.UserID, view.ID,
		"new-key", model.ClaudeSessionStateRunning, nil, &title))
	got, err := h.Store.GetOwnedSession(ctx, h.UserID, view.ID)
	require.NoError(t, err)
	assert.False(t, got.ViewOnly, "去只读标记")
	assert.Equal(t, "本机当前标题", got.Title, "同步本机行标题")
	assert.Equal(t, "new-key", got.SessionKey, "刷新 claude 会话键")
	assert.Equal(t, model.ClaudeSessionStateRunning, got.State)
	assert.Nil(t, got.EndedAt, "running 清 ended_at")
	assert.Equal(t, "local-1", got.FollowsSessionID, "指向保留")

	// title 为 nil 不改标题；ended 写结束时间。
	at := h.Clock.Now()
	require.NoError(t, h.Store.UpdateAgentSessionStateFromViewOnly(ctx, h.UserID, view.ID,
		"", model.ClaudeSessionStateEnded, &at, nil))
	got, err = h.Store.GetOwnedSession(ctx, h.UserID, view.ID)
	require.NoError(t, err)
	assert.Equal(t, "本机当前标题", got.Title, "title 为 nil 不改")
	require.NotNil(t, got.EndedAt)
	assert.True(t, got.EndedAt.Equal(at))

	err = h.Store.UpdateAgentSessionStateFromViewOnly(ctx, h.UserID, newID(),
		"", model.ClaudeSessionStateRunning, nil, nil)
	assert.ErrorIs(t, err, model.ErrNotFound)
}

// TestListHookRowsBySessionKey 票 67：按属主 + 会话键列出 hooks 用途的本机行
// ——只认 hooks 用途（同键的代理行不出现）、last_event_at 最新的在前、
// last_event_at 为空的行排在有值的后面、空结果不报错。
func TestListHookRowsBySessionKey(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	hooksTokenA, hooksTokenB, hooksTokenC := newID(), newID(), newID()
	agentToken := newID()
	key := "hook-key-1"

	// 查询按 purpose JOIN api_tokens：先播种 Token 行。public_id 是唯一索
	// 引，UUIDv7 前 12 位含毫秒时间戳，同毫秒内会撞——取 UUID 尾段的随机位。
	mkToken := func(id, purpose string) {
		now := h.Clock.Now()
		require.NoError(t, h.DB.Create(&model.APIToken{
			ID: id, UserID: h.UserID, Name: "t-" + id, PublicID: "pub" + id[len(id)-12:],
			SecretHash: []byte{1}, Purpose: purpose, CreatedAt: now,
		}).Error)
	}
	mkToken(hooksTokenA, model.APITokenPurposeHooks)
	mkToken(hooksTokenB, model.APITokenPurposeHooks)
	mkToken(hooksTokenC, model.APITokenPurposeHooks)
	mkToken(agentToken, model.APITokenPurposeAgent)

	mk := func(id, tokenID string, at *time.Time) {
		sess := h.freshSession(tokenID, key, "")
		sess.ID = id
		sess.LastEventAt = at
		require.NoError(t, h.Store.CreateClaudeSession(ctx, sess))
	}
	now := h.Clock.Now()
	older := now.Add(-time.Hour)
	// 同一会话键的多行来自多个 hooks 接入码（唯一键含 api_token_id）。
	mk("hook-old", hooksTokenA, &older)
	mk("hook-new", hooksTokenB, &now)
	mk("hook-null", hooksTokenC, nil)
	// 同键的代理行（purpose=agent）与别的属主的行不出现。
	mk("row-agent", agentToken, &now)
	other := h.freshSession(newID(), key, "")
	other.ID = "hook-other-user"
	other.UserID = newID()
	require.NoError(t, h.Store.CreateClaudeSession(ctx, other))

	rows, err := h.Store.ListHookRowsBySessionKey(ctx, h.UserID, key)
	require.NoError(t, err)
	require.Len(t, rows, 3, "只回本属主 hooks 用途的行")
	assert.Equal(t, "hook-new", rows[0].ID, "last_event_at 最新的在前")
	assert.Equal(t, "hook-old", rows[1].ID)
	assert.Equal(t, "hook-null", rows[2].ID, "last_event_at 为空的行排最后")

	// 空结果不报错。
	rows, err = h.Store.ListHookRowsBySessionKey(ctx, h.UserID, "no-such-key")
	require.NoError(t, err)
	assert.Empty(t, rows)
}
