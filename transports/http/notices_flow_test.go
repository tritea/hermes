// 通知接口与一轮工作结束流程的黑盒用例（票 11）：真实路由、真实装配、
// 临时库、假时钟。Stop 按真实节奏走 HTTP：不在电脑前 → 提醒 + 追问窗口；
// 窗口内经 REST 提交指令 → 带指令续做；窗口耗完 → 空回应。
package http_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// stopBody 构造一条 Stop 载荷。
func stopBody(sessionKey string, hookActive bool) []byte {
	return []byte(`{"session_id":"` + sessionKey + `","cwd":"/x/hermes","stop_hook_active":` +
		boolJSON(hookActive) + `,"last_assistant_message":"第一轮完成","background_tasks":[],"session_crons":[]}`)
}

// boolJSON 布尔的 JSON 字面量。
func boolJSON(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// enableWatch 把 Token 的值守模式打开（含挂起时长）：Stop 才会挂起并发提醒。
func enableWatch(t *testing.T, k *testkit.Kit, token string, holdSeconds int) {
	t.Helper()
	require.NoError(t, k.DB.Model(&model.APIToken{}).
		Where("id = ?", tokenIDOf(t, k, token)).
		Updates(map[string]any{"watch_mode": true, "stop_hold_seconds": holdSeconds}).Error)
}

// watchStopUser 建用户与 Token（值守开启），登记一个会话。
func watchStopUser(t *testing.T, k *testkit.Kit, email, sessionKey string) (token, uid, sessionID string) {
	t.Helper()
	token = hookUser(t, k, email)
	enableWatch(t, k, token, 60)
	// 打开邮件渠道：值守提醒才会进入出站表（取消用例要断言它）。
	status, env := k.DoJSON(http.MethodPatch, "/api/v1/settings", k.Token,
		map[string]any{"notify_email": true})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	uid = getUserIDByEmail(t, k, email)
	k.PostHookRaw(token, "user-prompt-submit", []byte(`{"session_id":"`+sessionKey+`","cwd":"/x/hermes"}`))
	sess, ok := sessionRowOf(t, k, uid, true)
	require.True(t, ok)
	return token, uid, sess.ID
}

// drainStop 驱动假时钟直到挂起的 Stop 返回：计时器注册晚于断言点，小步
// 推进并让出调度，确保注册之后才到期（60 秒窗口，60 步 × 2 秒足够）。
func drainStop(t *testing.T, k *testkit.Kit, done <-chan testkit.HookResult) testkit.HookResult {
	t.Helper()
	for range 60 {
		select {
		case res := <-done:
			return res
		default:
		}
		time.Sleep(5 * time.Millisecond)
		k.Clock.Advance(2 * time.Second)
	}
	t.Fatal("挂起的 Stop 在推进 120 秒后仍未返回")
	return testkit.HookResult{}
}

// TestNoticesFlow_ListAndRead 提醒列表与已读标记（api.md 第 7 节）：
// 分页新的在前、正文随条目、已读幂等、hermes_ 403、未登录 401、
// 非属主 404。
func TestNoticesFlow_ListAndRead(t *testing.T) {
	k := testkit.New(t)
	token, uid, _ := watchStopUser(t, k, "notices@example.com", "sess-n1")

	// 值守开启的 Stop：提醒产生，挂起开始，推进时钟收尾。
	done := postStopAsync(k, token, stopBody("sess-n1", false))
	require.Eventually(t, func() bool {
		var n int64
		k.DB.Model(&model.Notice{}).Where("user_id = ?", uid).Count(&n)
		return n == 1
	}, 2*time.Second, 5*time.Millisecond, "值守开启的 Stop 必须产生提醒")
	drainStop(t, k, done)

	// 列表：新的在前，正文与摘要字段都在（REST 用 Access Token，不是 API Token）。
	status, env := k.DoJSON(http.MethodGet, "/api/v1/notices?page=1&limit=20", k.Token, nil)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	var data struct {
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &data))
	require.Len(t, data.Items, 1)
	item := data.Items[0]
	assert.Equal(t, model.NoticeKindTurnFinished, item["kind"])
	assert.Equal(t, "hermes", item["title"], "标题取项目名")
	assert.Equal(t, "第一轮完成", item["body"], "正文是最后一条回复")
	assert.Nil(t, item["read_at"])
	assert.NotNil(t, item["hold_ended_at"], "挂起到点后列表条目带等待已结束时间")
	assert.NotEmpty(t, item["session_id"])
	assert.EqualValues(t, 1, env.Meta["total"])

	// 已读：204，read_at 落库；再标一次仍 204（幂等）。
	noticeID := item["id"].(string)
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/notices/"+noticeID+"/read", k.Token, nil)
	require.Equal(t, http.StatusNoContent, status)
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/notices/"+noticeID+"/read", k.Token, nil)
	assert.Equal(t, http.StatusNoContent, status, "已读过的再标一次仍 204")
	var row model.Notice
	require.NoError(t, k.DB.Where("id = ?", noticeID).First(&row).Error)
	require.NotNil(t, row.ReadAt)

	status, env = k.DoJSON(http.MethodGet, "/api/v1/notices", k.Token, nil)
	require.Equal(t, http.StatusOK, status)
	require.NoError(t, json.Unmarshal(env.Data, &data))
	require.Len(t, data.Items, 1)
	require.NotNil(t, data.Items[0]["read_at"], "列表条目反映已读")

	// 鉴权：未登录 401；hermes_ 前缀 403（API Token 只能上报 hook）。
	status, _ = k.DoJSON(http.MethodGet, "/api/v1/notices", "", nil)
	assert.Equal(t, http.StatusUnauthorized, status)
	status, _ = k.DoJSON(http.MethodGet, "/api/v1/notices", "hermes_-token-shape", nil)
	assert.Equal(t, http.StatusForbidden, status)

	// 非属主按 404：另一个用户的接口看不见别人的提醒。
	other := k.NewUser("other-notices@example.com", "password-123")
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/notices/"+noticeID+"/read", other, nil)
	assert.Equal(t, http.StatusNotFound, status)
	status, env = k.DoJSON(http.MethodGet, "/api/v1/notices", other, nil)
	require.Equal(t, http.StatusOK, status)
	require.NoError(t, json.Unmarshal(env.Data, &data))
	assert.Empty(t, data.Items, "别人的列表是空的")
}

// TestStopFlow_FollowupWindowInstruction 值守开启的 Stop 开始挂起；
// 挂起期间经 REST 提交指令 → 调用收到带指令续做，待发通知取消，会话回
// running；续做后的结束（stop_hook_active）直接放行不再挂起。
func TestStopFlow_FollowupWindowInstruction(t *testing.T) {
	k := testkit.New(t)
	token, uid, sessionID := watchStopUser(t, k, "followup@example.com", "sess-f1")

	done := postStopAsync(k, token, stopBody("sess-f1", false))
	require.Eventually(t, func() bool {
		sess, ok := sessionRowOf(t, k, uid, false)
		return ok && sess.FollowupUntil != nil
	}, 2*time.Second, 5*time.Millisecond, "追问窗口必须开启")

	// “另一个标签页”提交指令：REST 正常业务路径（api.md 第 8 节）。
	status, env := k.PostJSON("/api/v1/sessions/"+sessionID+"/instructions",
		map[string]string{"body": "把测试补完再停"})
	require.Equal(t, http.StatusCreated, status, "%+v", env.Error)

	res := <-done
	assert.Equal(t, http.StatusOK, res.Status)
	assert.Contains(t, string(res.Body), `"decision":"block"`)
	assert.Contains(t, string(res.Body), "把测试补完再停", "reason 是固定说明加指令正文")
	assert.NotContains(t, string(res.Body), "hookSpecificOutput")

	// 会话回 running、窗口关闭、指令已送达（via=followup）。
	sess, _ := sessionRowOf(t, k, uid, true)
	assert.Equal(t, model.ClaudeSessionStateRunning, sess.State)
	assert.Nil(t, sess.FollowupUntil)
	var inst model.Instruction
	require.NoError(t, k.DB.Where("claude_session_id = ?", sessionID).First(&inst).Error)
	assert.Equal(t, model.InstructionDeliveredViaFollowup, inst.DeliveredVia)

	// 待发通知已取消，提醒不标等待已结束。
	var outboxRows []model.NotificationOutbox
	require.NoError(t, k.DB.Where("user_id = ?", uid).Find(&outboxRows).Error)
	require.NotEmpty(t, outboxRows)
	for _, row := range outboxRows {
		assert.Equal(t, model.OutboxStatusCancelled, row.Status)
	}
	var notice model.Notice
	require.NoError(t, k.DB.Where("user_id = ?", uid).First(&notice).Error)
	assert.NotNil(t, notice.HoldEndedAt, "指令续做即等待结束，提醒标为等待已结束")

	// 续做后的结束（ADR-0009）：仍要开窗口并产生第二条提醒——续做后的
	// 那一轮工作真正完成了，用户需要知道。
	k.Clock.Advance(time.Minute)
	done = postStopAsync(k, token, stopBody("sess-f1", true))
	pass := drainStop(t, k, done)
	assert.Equal(t, http.StatusOK, pass.Status)
	assert.Equal(t, "{}", string(pass.Body))
	sess, _ = sessionRowOf(t, k, uid, true)
	assert.Equal(t, model.ClaudeSessionStateIdle, sess.State)
	assert.Nil(t, sess.FollowupUntil)
	var notices int64
	require.NoError(t, k.DB.Model(&model.Notice{}).Where("user_id = ?", uid).Count(&notices).Error)
	assert.Equal(t, int64(2), notices, "续做后的结束再发一条提醒")
}

// TestStopFlow_WindowExpiry 值守挂起耗完回空回应；提醒可从接口读到并
// 标为等待已结束；入口记录记 held。
func TestStopFlow_WindowExpiry(t *testing.T) {
	k := testkit.New(t)
	token, uid, _ := watchStopUser(t, k, "expiry@example.com", "sess-e1")

	done := postStopAsync(k, token, stopBody("sess-e1", false))
	res := drainStop(t, k, done)
	assert.Equal(t, http.StatusOK, res.Status)
	assert.Equal(t, "{}", string(res.Body), "窗口结束回空回应")

	sess, _ := sessionRowOf(t, k, uid, true)
	assert.Equal(t, model.ClaudeSessionStateIdle, sess.State)
	assert.Nil(t, sess.FollowupUntil, "窗口结束 followup_until 清空")

	row := hookRowOf(t, k, tokenIDOf(t, k, token), model.HookEventStop)
	assert.Equal(t, model.HookOutcomeHeld, row.Outcome, "值守挂起的入口记录记 held")

	var notice model.Notice
	require.NoError(t, k.DB.Where("user_id = ?", uid).First(&notice).Error)
	require.NotNil(t, notice.HoldEndedAt, "挂起到点后提醒标为等待已结束")

	// notice.created 进了事件流（api.md 第 9 节）。REST 用 Access Token。
	status, env, page := k.GetEvents(k.Token, "cursor=0")
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, env.Error)
	var found bool
	for _, ev := range page.Events {
		if ev.Type == string(model.UserEventNoticeCreated) {
			found = true
			assert.Equal(t, "hermes", ev.Payload["title"])
			_, hasBody := ev.Payload["body"]
			assert.False(t, hasBody, "事件载荷是摘要视图，不放正文")
		}
	}
	assert.True(t, found, "事件流里必须有 notice.created")
}

// TestStopFlow_WatchOffIsFast 值守关闭（默认）：Stop 立即回 {}，不建提醒、
// 不发通知；最近的本地活动与后台任务都不改变这个结果（presence 已废除）。
func TestStopFlow_WatchOffIsFast(t *testing.T) {
	k := testkit.New(t)
	token := hookUser(t, k, "watchoff@example.com")
	uid := getUserIDByEmail(t, k, "watchoff@example.com")

	// 刚提交过提示词，且后台任务列表非空：旧启发式会直接放行，新行为也是。
	k.PostHookRaw(token, "user-prompt-submit", []byte(`{"session_id":"sess-p1","cwd":"/x/hermes"}`))
	busy := []byte(`{"session_id":"sess-p1","cwd":"/x/hermes","stop_hook_active":false,` +
		`"last_assistant_message":"等后台","background_tasks":[{"id":"b1"}],"session_crons":[]}`)
	res := k.PostHookRaw(token, "stop", busy)
	assert.Equal(t, http.StatusOK, res.Status)
	assert.Equal(t, "{}", string(res.Body), "值守关闭立即放行")
	row := hookRowOf(t, k, tokenIDOf(t, k, token), model.HookEventStop)
	assert.Equal(t, model.HookOutcomePassed, row.Outcome)

	var notices, outbox int64
	require.NoError(t, k.DB.Model(&model.Notice{}).Where("user_id = ?", uid).Count(&notices).Error)
	require.NoError(t, k.DB.Model(&model.NotificationOutbox{}).Where("user_id = ?", uid).Count(&outbox).Error)
	assert.Equal(t, int64(0), notices, "值守关闭不产生提醒")
	assert.Equal(t, int64(0), outbox, "值守关闭不发通知")
	sess, _ := sessionRowOf(t, k, uid, true)
	assert.Equal(t, model.ClaudeSessionStateIdle, sess.State)
}

// postStopAsync 在后台发一次 Stop（追问窗口分支会把调用挂起）。
func postStopAsync(k *testkit.Kit, token string, body []byte) <-chan testkit.HookResult {
	done := make(chan testkit.HookResult, 1)
	go func() { done <- k.PostHookRaw(token, "stop", body) }()
	return done
}

// TestNoticeEndHold_EndsHeldStop 挂起中从收件箱点“结束等待”（ADR-0011）：
// 204，挂起的 Stop 立即回空回应（不需要推进时钟），提醒标等待已结束。
func TestNoticeEndHold_EndsHeldStop(t *testing.T) {
	k := testkit.New(t)
	token, uid, sessionID := watchStopUser(t, k, "end-hold@example.com", "sess-end")
	done := postStopAsync(k, token, stopBody("sess-end", false))

	var notice model.Notice
	require.Eventually(t, func() bool {
		return k.DB.Where("user_id = ? AND claude_session_id = ?", uid, sessionID).First(&notice).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "挂起开始后必须创建提醒")

	status, env := k.DoJSON(http.MethodPost, "/api/v1/notices/"+notice.ID+"/end", k.Token, nil)
	require.Equal(t, http.StatusNoContent, status, "%+v", env.Error)

	select {
	case res := <-done:
		assert.Equal(t, http.StatusOK, res.Status)
		assert.Equal(t, "{}", string(res.Body))
	case <-time.After(2 * time.Second):
		t.Fatal("结束等待必须让挂起的 Stop 立即返回")
	}
	require.NoError(t, k.DB.Where("id = ?", notice.ID).First(&notice).Error)
	assert.NotNil(t, notice.HoldEndedAt, "提醒标等待已结束")
}

// TestNoticeDetail_Get 提醒详情（票 01，api.md 第 7 节）：GET
// /notices/{id} 条目与列表同形（id、kind、title、body、read_at、
// hold_ended_at、created_at、session_id，body 是解密后的正文）；未知或
// 非属主 404 not_found；hermes_ 凭证 403；未登录 401。
func TestNoticeDetail_Get(t *testing.T) {
	k := testkit.New(t)
	token, uid, sessionID := watchStopUser(t, k, "notice-detail@example.com", "sess-d1")
	owner := k.Token // 再建第二个用户会覆盖 k.Token，属主凭证先存下来。
	done := postStopAsync(k, token, stopBody("sess-d1", false))

	var notice model.Notice
	require.Eventually(t, func() bool {
		return k.DB.Where("user_id = ? AND claude_session_id = ?", uid, sessionID).First(&notice).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "挂起开始后必须创建提醒")

	// 200：详情条目八个键一个不少；挂起中的提醒 hold_ended_at 还是空。
	// 断言用 assert 不用 require：路由缺失时也要走完挂起收尾（drainStop），
	// 否则挂着的 Stop 会让测试服务器关不掉。
	status, env := k.DoJSON(http.MethodGet, "/api/v1/notices/"+notice.ID, owner, nil)
	assert.Equal(t, http.StatusOK, status, "详情接口必须 200：%+v", env.Error)
	var item map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &item))
	for _, key := range []string{"id", "kind", "title", "body", "read_at", "hold_ended_at", "created_at", "session_id"} {
		assert.Contains(t, item, key, "详情条目必须有 %s 键", key)
	}
	assert.Equal(t, notice.ID, item["id"])
	assert.Equal(t, model.NoticeKindTurnFinished, item["kind"])
	assert.Equal(t, "hermes", item["title"], "标题取项目名")
	assert.Equal(t, "第一轮完成", item["body"], "正文是解密后的最后一条回复")
	assert.Nil(t, item["read_at"])
	assert.Nil(t, item["hold_ended_at"], "挂起中的提醒还没有等待已结束时间")
	assert.Equal(t, sessionID, item["session_id"])
	assert.NotEmpty(t, item["created_at"])

	// 键集合与列表条目完全一致：前端用同一个 noticeItemSchema 解析两种条目。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/notices?page=1&limit=20", owner, nil)
	assert.Equal(t, http.StatusOK, status, "列表接口必须 200：%+v", env.Error)
	var list struct {
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &list))
	assert.Len(t, list.Items, 1)
	if len(list.Items) == 1 {
		assert.ElementsMatch(t, keysOf(list.Items[0]), keysOf(item), "详情条目的键集合必须与列表条目一致")
	}

	// 挂起耗完后详情条目也带等待已结束时间；标已读后 read_at 落进条目。
	drainStop(t, k, done)
	status, env = k.DoJSON(http.MethodGet, "/api/v1/notices/"+notice.ID, owner, nil)
	assert.Equal(t, http.StatusOK, status, "详情接口必须 200：%+v", env.Error)
	require.NoError(t, json.Unmarshal(env.Data, &item))
	assert.NotNil(t, item["hold_ended_at"], "挂起到点后详情条目带等待已结束时间")
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/notices/"+notice.ID+"/read", owner, nil)
	assert.Equal(t, http.StatusNoContent, status)
	status, env = k.DoJSON(http.MethodGet, "/api/v1/notices/"+notice.ID, owner, nil)
	assert.Equal(t, http.StatusOK, status, "详情接口必须 200：%+v", env.Error)
	require.NoError(t, json.Unmarshal(env.Data, &item))
	assert.NotNil(t, item["read_at"], "标已读后详情条目带 read_at")

	// 鉴权四态：未登录 401；hermes_ 凭证 403（API Token 只能上报 hook）；
	// 未知 id 与非属主 id 都按 404 not_found（api.md 第 1 节）。
	other := k.NewUser("notice-detail-other@example.com", "password-123")
	authCases := []struct {
		name  string
		token string
		id    string
		want  int
		code  string
	}{
		{"未登录", "", notice.ID, http.StatusUnauthorized, "unauthorized"},
		{"hermes_凭证", token, notice.ID, http.StatusForbidden, "forbidden"},
		{"未知id", owner, "notice-missing", http.StatusNotFound, "not_found"},
		{"非属主id", other, notice.ID, http.StatusNotFound, "not_found"},
	}
	for _, tc := range authCases {
		t.Run(tc.name, func(t *testing.T) {
			status, env := k.DoJSON(http.MethodGet, "/api/v1/notices/"+tc.id, tc.token, nil)
			assert.Equal(t, tc.want, status)
			require.NotNil(t, env.Error)
			assert.Equal(t, tc.code, env.Error.Code)
		})
	}
}

// keysOf 收集 JSON 对象的键：断言详情与列表条目同形用。
func keysOf(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	return keys
}
