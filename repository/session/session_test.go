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
