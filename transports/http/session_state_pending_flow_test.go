// 会话列表状态校正与待处理数的黑盒用例（票 06，spec 4.4）：GET /sessions
// 与 GET /sessions/{id} 的 state 按读视图层校正——有 pending 请求就是
// waiting；ended_at 非空就是 ended；存的是 waiting 但已无 pending 就是
// running；其余照存值。校正只影响回应，不改库里的状态机，也不发
// session.updated。列表与详情条目还要带 pending_requests 计数：只算该
// 会话、该属主的 status=pending 请求行，没有就是 0。
//
// 造数据方式与既有黑盒用例一致：hook 流（user-prompt-submit、
// permission-request、stop、session-end）+ 必要时 DB 直改/直插。两个约束
// 决定了哪些分支只能直改：一是入口事件会把同会话挂着的请求按“本地已
// 处理”过期（services/ingest 的 S1 判定），“存值不是 waiting 但有
// pending”与“同一会话多条 pending”只能直改存值/直插请求行；二是
// SessionEnd 之后入口事件会清 ended_at，双条件并存也只能直改。票 06
// 明确允许 hook 流+DB 直改会话行/插请求行。只断言 HTTP JSON 与库行
// 原值，校正在哪个 Go 函数里做由实现定。
package http_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// sessionRowByID 按会话行 ID 取当前库值：断言“校正不改库”用。
func sessionRowByID(t *testing.T, k *testkit.Kit, id string) model.ClaudeSession {
	t.Helper()
	var row model.ClaudeSession
	require.NoError(t, k.DB.Where("id = ?", id).First(&row).Error,
		"会话行必须存在：%s", id)
	return row
}

// pendingRowsOf 轮询到某会话恰好有 want 条 pending 请求行，返回这些行。
// sessionID 是会话行 ID（requests.claude_session_id），不是 session_key。
func pendingRowsOf(t *testing.T, k *testkit.Kit, uid, sessionID string, want int) []model.Request {
	t.Helper()
	var rows []model.Request
	require.Eventually(t, func() bool {
		err := k.DB.Where("user_id = ? AND claude_session_id = ? AND status = ?",
			uid, sessionID, model.RequestStatusPending).
			Order("created_at ASC").Find(&rows).Error
		return err == nil && len(rows) == want
	}, 2*time.Second, 5*time.Millisecond,
		"会话 %s 必须恰好有 %d 条 pending 请求", sessionID, want)
	return rows
}

// assertCorrectedState 断言列表与详情两个端点的 state 都是校正后的值。
func assertCorrectedState(t *testing.T, k *testkit.Kit, access, sessionID, want string) {
	t.Helper()
	item := sessionsItemOf(t, k, access, sessionID)
	assert.Equal(t, want, item["state"], "列表 state 必须按读视图校正")
	detail := sessionDetail(t, k, access, sessionID)
	assert.Equal(t, want, detail["state"], "详情 state 必须与列表一致")
}

// registerSess 用 UserPromptSubmit 给指定用户登记一个会话并返回会话行。
func registerSess(t *testing.T, k *testkit.Kit, apiToken, sessionID, email string) model.ClaudeSession {
	t.Helper()
	uid := k.OwnerIDByEmail(email)
	res := k.PostHook(apiToken, "user-prompt-submit", map[string]any{
		"session_id": sessionID, "cwd": "/x/hermes",
	})
	require.Equal(t, http.StatusOK, res.Status, "%s", res.Body)
	return sessionRowByAgent(t, k, uid, sessionID, "")
}

// insertPendingRequest 直插一条 pending 请求行（fixture 缝）：同一会话的
// 第二条 pending 无法经 hook 流造出——下一个入口事件会把先挂着的请求按
// “本地已处理”过期。计数与校正都只认 status='pending' 的行，插行足以。
func insertPendingRequest(t *testing.T, k *testkit.Kit, uid, sessionID, id string) model.Request {
	t.Helper()
	row := model.Request{
		ID:              id,
		UserID:          uid,
		ClaudeSessionID: sessionID,
		Kind:            model.RequestKindPermission,
		Status:          model.RequestStatusPending,
		HookEvent:       model.HookEventPermissionRequest,
		ToolName:        "Bash",
		Summary:         "插行造的待处理请求",
		// 比 hook 流造的行晚一分钟：计数查询按 created_at ASC 取行时顺序确定。
		CreatedAt: k.Clock.Now().Add(time.Minute),
	}
	require.NoError(t, k.DB.Create(&row).Error, "直插 pending 请求行失败")
	return row
}

// TestSessionsFlow_PendingRequestsCounted 列表与详情条目带 pending_requests
// 计数（票 06）：多条 pending 全数、没有 pending 是 0（键必须在）、决策
// 之后只算仍 pending 的那条（done 不计）；计数按属主隔离，别人的 pending
// 不串数。
func TestSessionsFlow_PendingRequestsCounted(t *testing.T) {
	k := testkit.New(t)
	access := k.NewUser("sess-pending@example.com", "password-123")
	apiToken := k.CreateAPIToken("计数机")
	uid := getUserIDByEmail(t, k, "sess-pending@example.com")

	// 两个会话：A 将有两条 pending，B 始终没有。
	sessTwo := registerSess(t, k, apiToken, "pend-two-a1b2c3d4", "sess-pending@example.com")
	sessZero := registerSess(t, k, apiToken, "pend-zero-e5f6g7h8", "sess-pending@example.com")

	// A 的第一条：经 hook 流挂起一条真实请求。
	heldFirst := make(chan testkit.HookResult, 1)
	go func() {
		heldFirst <- k.PostHookRaw(apiToken, "permission-request",
			[]byte(bashHookBodyFor("pend-two-a1b2c3d4", "npm run lint")))
	}()
	held := pendingRowsOf(t, k, uid, sessTwo.ID, 1)
	// A 的第二条：直插（S1 判定让同会话第二条挂起调用必过期，见文件头）。
	insertPendingRequest(t, k, uid, sessTwo.ID, "req-pend-fix-0001")
	twoPending := pendingRowsOf(t, k, uid, sessTwo.ID, 2)

	// 列表与详情：A 是 2，B 是 0（键存在、值为 0）。
	item := sessionsItemOf(t, k, access, sessTwo.ID)
	assert.Equal(t, float64(2), item["pending_requests"], "多条 pending 全数")
	detail := sessionDetail(t, k, access, sessTwo.ID)
	assert.Equal(t, float64(2), detail["pending_requests"], "详情与列表同形")

	item = sessionsItemOf(t, k, access, sessZero.ID)
	require.Contains(t, item, "pending_requests", "没有 pending 也要带计数键")
	assert.Equal(t, float64(0), item["pending_requests"], "没有 pending 计数是 0")
	detail = sessionDetail(t, k, access, sessZero.ID)
	assert.Equal(t, float64(0), detail["pending_requests"], "详情与列表同形")

	// 决策掉挂起的那条：只剩插行那条仍 pending，计数降为 1——已 done 的
	// 请求不算进计数。
	st, env := decideJSON(k, held[0].ID, map[string]any{"type": "deny"})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	readHeld(t, heldFirst)

	item = sessionsItemOf(t, k, access, sessTwo.ID)
	assert.Equal(t, float64(1), item["pending_requests"], "计数只算仍 pending 的请求")

	// 决策掉插行那条（没有持有调用的行也走同一决策路径）：归零。
	st, env = decideJSON(k, twoPending[1].ID, map[string]any{"type": "deny"})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)

	item = sessionsItemOf(t, k, access, sessTwo.ID)
	assert.Equal(t, float64(0), item["pending_requests"], "全部决策后计数归 0")
	item = sessionsItemOf(t, k, access, sessZero.ID)
	assert.Equal(t, float64(0), item["pending_requests"], "本用户无 pending 的会话仍是 0")

	// 属主隔离：别人的 pending 不串进本用户的任何条目。
	otherAccess := k.NewUser("sess-pending-other@example.com", "password-123")
	otherAPIToken := k.CreateAPIToken("别人机")
	otherUID := getUserIDByEmail(t, k, "sess-pending-other@example.com")
	otherSess := registerSess(t, k, otherAPIToken, "pend-other-99w1x2y3", "sess-pending-other@example.com")
	otherHeld := make(chan testkit.HookResult, 1)
	go func() {
		otherHeld <- k.PostHookRaw(otherAPIToken, "permission-request",
			[]byte(bashHookBodyFor("pend-other-99w1x2y3", "npm run other")))
	}()
	otherPending := pendingRowsOf(t, k, otherUID, otherSess.ID, 1)

	items, _ := sessionsList(t, k, access, "")
	for _, it := range items {
		assert.Equal(t, float64(0), it["pending_requests"],
			"别人的 pending 不得计入会话 %v", it["id"])
	}
	otherItem := sessionsItemOf(t, k, otherAccess, otherSess.ID)
	assert.Equal(t, float64(1), otherItem["pending_requests"], "别家自己的视角计数正常")

	// 收尾别人的挂起调用。
	st, env = decideJSON(k, otherPending[0].ID, map[string]any{"type": "deny"})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	readHeld(t, otherHeld)
}

// TestSessionsFlow_EffectiveState 四条校正规则的黑盒覆盖（票 06，spec 4.4）。
// 每个分支先造出“存值与事实不一致”的会话，再断言列表与详情的 state 都是
// 校正后的值，且库行的存值没有被读改写；规则按票面顺序，pending 优先于
// ended_at。全程不得出现 session.updated（校正不发事件）。
func TestSessionsFlow_EffectiveState(t *testing.T) {
	k := testkit.New(t)
	access := k.NewUser("sess-corr@example.com", "password-123")
	apiToken := k.CreateAPIToken("校正机")
	uid := getUserIDByEmail(t, k, "sess-corr@example.com")

	// 会话 P：有 pending 请求但存值是 running。真实系统里入口事件会把同
	// 会话挂着的请求过期掉，无法经 hook 流造出这个组合，存值直改（票 06
	// 允许）：permission-request 先把存值打到 waiting，再直改回 running，
	// 请求还挂着——读视图必须给出 waiting。
	pendID := "corr-pending-a1b2c3d4"
	sessPend := registerSess(t, k, apiToken, pendID, "sess-corr@example.com")
	heldPend := make(chan testkit.HookResult, 1)
	go func() {
		heldPend <- k.PostHookRaw(apiToken, "permission-request",
			[]byte(bashHookBodyFor(pendID, "npm test")))
	}()
	pending := pendingRowsOf(t, k, uid, sessPend.ID, 1)
	require.NoError(t, k.DB.Model(&model.ClaudeSession{}).
		Where("id = ?", sessPend.ID).Update("state", model.ClaudeSessionStateRunning).Error,
		"直改存值 running（造“有 pending 但存值不是 waiting”）")
	require.Equal(t, model.ClaudeSessionStateRunning, sessionRowByID(t, k, sessPend.ID).State,
		"前置：存值 running")

	t.Run("有pending请求就是waiting", func(t *testing.T) {
		assertCorrectedState(t, k, access, sessPend.ID, "waiting")
		// 校正不改库：存值还是 running。
		assert.Equal(t, model.ClaudeSessionStateRunning, sessionRowByID(t, k, sessPend.ID).State,
			"读视图校正不得改写库里的状态")
	})

	// 同一会话叠加规则次序：DB 直写 ended_at（hook 流到此会清它），
	// pending 与 ended_at 同时成立时按票面顺序 pending 赢。
	require.NoError(t, k.DB.Model(&model.ClaudeSession{}).
		Where("id = ?", sessPend.ID).Update("ended_at", k.Clock.Now()).Error,
		"直写 ended_at 造出双条件并存")
	t.Run("pending优先于ended_at", func(t *testing.T) {
		assertCorrectedState(t, k, access, sessPend.ID, "waiting")
	})

	// 决策之后：pending 没了、ended_at 还在 → ended。
	st, env := decideJSON(k, pending[0].ID, map[string]any{"type": "deny"})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	readHeld(t, heldPend)
	t.Run("无pending且有ended_at就是ended", func(t *testing.T) {
		assertCorrectedState(t, k, access, sessPend.ID, "ended")
		assert.Equal(t, model.ClaudeSessionStateRunning, sessionRowByID(t, k, sessPend.ID).State,
			"库里仍是原存值 running")
	})

	// 会话 E：ended_at 非空、无 pending（/exit 路径）。SessionEnd 只记
	// 时间点，存值停在 idle——读视图必须给出 ended。
	endID := "corr-ended-e5f6g7h8"
	sessEnd := registerSess(t, k, apiToken, endID, "sess-corr@example.com")
	require.Equal(t, http.StatusOK,
		k.PostHook(apiToken, "stop", map[string]any{"session_id": endID, "stop_hook_active": false}).Status)
	require.Equal(t, http.StatusOK,
		k.PostHook(apiToken, "session-end", map[string]any{"session_id": endID, "reason": "other"}).Status)
	sessEnd = sessionRowByID(t, k, sessEnd.ID)
	require.NotNil(t, sessEnd.EndedAt, "前置：ended_at 已记录")
	require.Equal(t, model.ClaudeSessionStateIdle, sessEnd.State, "前置：存值停在 idle")
	t.Run("ended_at非空就是ended", func(t *testing.T) {
		assertCorrectedState(t, k, access, sessEnd.ID, "ended")
		assert.Equal(t, model.ClaudeSessionStateIdle, sessionRowByID(t, k, sessEnd.ID).State,
			"库里不进终态，存值仍是 idle")
	})

	// 会话 R：存值 waiting 但已无 pending（决策热路径不回写状态）。
	// 读视图必须给出 running。
	staleID := "corr-stale-99w1x2y3"
	sessStale := registerSess(t, k, apiToken, staleID, "sess-corr@example.com")
	heldStale := make(chan testkit.HookResult, 1)
	go func() {
		heldStale <- k.PostHookRaw(apiToken, "permission-request",
			[]byte(bashHookBodyFor(staleID, "go build ./...")))
	}()
	staleReq := pendingRowsOf(t, k, uid, sessStale.ID, 1)
	st, env = decideJSON(k, staleReq[0].ID, map[string]any{"type": "deny"})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	readHeld(t, heldStale)
	sessStale = sessionRowByID(t, k, sessStale.ID)
	require.Equal(t, model.ClaudeSessionStateWaiting, sessStale.State, "前置：存值留在 waiting")
	t.Run("存waiting但已无pending就是running", func(t *testing.T) {
		assertCorrectedState(t, k, access, sessStale.ID, "running")
		assert.Equal(t, model.ClaudeSessionStateWaiting, sessionRowByID(t, k, sessStale.ID).State,
			"库存值不被回写，仍是 waiting")
	})

	// 会话 I：idle、无 pending、无 ended_at——其余照存值返回。
	idleID := "corr-idle-77p1q2r3"
	sessIdle := registerSess(t, k, apiToken, idleID, "sess-corr@example.com")
	require.Equal(t, http.StatusOK,
		k.PostHook(apiToken, "stop", map[string]any{"session_id": idleID, "stop_hook_active": false}).Status)
	sessIdle = sessionRowByID(t, k, sessIdle.ID)
	require.Equal(t, model.ClaudeSessionStateIdle, sessIdle.State, "前置：存值 idle")
	t.Run("其余照存值返回", func(t *testing.T) {
		assertCorrectedState(t, k, access, sessIdle.ID, "idle")
	})

	// 会话 U：--resume 路径（票 06 验收：恢复后回到原状态）。结束之后再
	// 来一条入口事件，库里 ended_at 清掉、存值回 running——读视图不得再
	// 显示 ended。
	resumeID := "corr-resume-55m1n2o3"
	sessResume := registerSess(t, k, apiToken, resumeID, "sess-corr@example.com")
	require.Equal(t, http.StatusOK,
		k.PostHook(apiToken, "session-end", map[string]any{"session_id": resumeID, "reason": "other"}).Status)
	sessResume = sessionRowByID(t, k, sessResume.ID)
	require.NotNil(t, sessResume.EndedAt, "前置：/exit 已记结束时间点")
	t.Run("ended之后resume回到原状态", func(t *testing.T) {
		assertCorrectedState(t, k, access, sessResume.ID, "ended")
		require.Equal(t, http.StatusOK,
			k.PostHook(apiToken, "user-prompt-submit", map[string]any{"session_id": resumeID, "cwd": "/x/hermes"}).Status,
			"同一 session_id 再来事件：会话复用同一行")
		assertCorrectedState(t, k, access, sessResume.ID, "running")
		resumed := sessionRowByID(t, k, sessResume.ID)
		assert.Nil(t, resumed.EndedAt, "复用会话时 ended_at 清掉")
		assert.Equal(t, model.ClaudeSessionStateRunning, resumed.State)
	})

	// 票 68 审查第 14 条补正：ingest 的 hook 上报会发 session.updated（上面
	// 的 hook 调用已产生它们），但读视图校正不发——读端点前后事件数不增加。
	var before int64
	require.NoError(t, k.DB.Model(&model.UserEvent{}).
		Where("user_id = ? AND type = ?", uid, string(model.UserEventSessionUpdated)).
		Count(&before).Error)
	_, _ = sessionsList(t, k, k.Token, "")
	_ = sessionDetail(t, k, k.Token, sessResume.ID)
	var after int64
	require.NoError(t, k.DB.Model(&model.UserEvent{}).
		Where("user_id = ? AND type = ?", uid, string(model.UserEventSessionUpdated)).
		Count(&after).Error)
	assert.Equal(t, before, after, "读视图校正只影响回应，不得额外发 session.updated")
}
