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

// awayStopUser 建用户与 Token，登记一个不在电脑前的会话（先提交提示词，
// 再把假时钟推过 presence 300 秒）。
func awayStopUser(t *testing.T, k *testkit.Kit, email, sessionKey string) (token, uid, sessionID string) {
	t.Helper()
	token = hookUser(t, k, email)
	uid = getUserIDByEmail(t, k, email)
	k.PostHookRaw(token, "user-prompt-submit", []byte(`{"session_id":"`+sessionKey+`","cwd":"/x/hermes"}`))
	k.Clock.Advance(600 * time.Second) // 提示词是 10 分钟前：超出 presence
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
	token, uid, _ := awayStopUser(t, k, "notices@example.com", "sess-n1")

	// 不在电脑前的 Stop：提醒产生，窗口挂起，推进时钟收尾。
	done := postStopAsync(k, token, stopBody("sess-n1", false))
	require.Eventually(t, func() bool {
		var n int64
		k.DB.Model(&model.Notice{}).Where("user_id = ?", uid).Count(&n)
		return n == 1
	}, 2*time.Second, 5*time.Millisecond, "不在电脑前的 Stop 必须产生提醒")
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

// TestStopFlow_FollowupWindowInstruction 不在电脑前的 Stop 开追问窗口；
// 窗口内经 REST 提交指令 → 挂起的调用收到带指令续做，会话回 running；
// 续做后的结束（stop_hook_active）直接放行不再开窗口（验收清单第 2、3 条）。
func TestStopFlow_FollowupWindowInstruction(t *testing.T) {
	k := testkit.New(t)
	token, uid, sessionID := awayStopUser(t, k, "followup@example.com", "sess-f1")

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

	// 续做后的结束：直接放行，不再开窗口、不发第二条提醒。
	k.Clock.Advance(time.Minute)
	pass := k.PostHookRaw(token, "stop", stopBody("sess-f1", true))
	assert.Equal(t, http.StatusOK, pass.Status)
	assert.Equal(t, "{}", string(pass.Body))
	sess, _ = sessionRowOf(t, k, uid, true)
	assert.Equal(t, model.ClaudeSessionStateIdle, sess.State)
	assert.Nil(t, sess.FollowupUntil)
	var notices int64
	require.NoError(t, k.DB.Model(&model.Notice{}).Where("user_id = ?", uid).Count(&notices).Error)
	assert.Equal(t, int64(1), notices)
}

// TestStopFlow_WindowExpiry 窗口耗完回空回应；提醒可从接口读到；
// 入口记录记 held（验收清单第 2 条的窗口一半）。
func TestStopFlow_WindowExpiry(t *testing.T) {
	k := testkit.New(t)
	token, uid, _ := awayStopUser(t, k, "expiry@example.com", "sess-e1")

	done := postStopAsync(k, token, stopBody("sess-e1", false))
	res := drainStop(t, k, done)
	assert.Equal(t, http.StatusOK, res.Status)
	assert.Equal(t, "{}", string(res.Body), "窗口结束回空回应")

	sess, _ := sessionRowOf(t, k, uid, true)
	assert.Equal(t, model.ClaudeSessionStateIdle, sess.State)
	assert.Nil(t, sess.FollowupUntil, "窗口结束 followup_until 清空")

	row := hookRowOf(t, k, tokenIDOf(t, k, token), model.HookEventStop)
	assert.Equal(t, model.HookOutcomeHeld, row.Outcome, "追问窗口的入口记录记 held")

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

// TestStopFlow_PresentOrBackground 在电脑前与后台任务未完都直接放行，
// 不发提醒、不挂起（验收清单第 1 条的黑盒一半）。
func TestStopFlow_PresentOrBackground(t *testing.T) {
	k := testkit.New(t)
	token, uid, _ := awayStopUser(t, k, "present@example.com", "sess-p1")

	// 在电脑前：重新提交一次提示词（presence 之内）。
	k.PostHookRaw(token, "user-prompt-submit", []byte(`{"session_id":"sess-p1","cwd":"/x/hermes"}`))
	res := k.PostHookRaw(token, "stop", stopBody("sess-p1", false))
	assert.Equal(t, http.StatusOK, res.Status)
	assert.Equal(t, "{}", string(res.Body))
	row := hookRowOf(t, k, tokenIDOf(t, k, token), model.HookEventStop)
	assert.Equal(t, model.HookOutcomePassed, row.Outcome)

	// 后台任务未完：不在电脑前但 background_tasks 非空。
	k.Clock.Advance(600 * time.Second)
	busy := []byte(`{"session_id":"sess-p1","cwd":"/x/hermes","stop_hook_active":false,` +
		`"last_assistant_message":"等后台","background_tasks":[{"id":"b1"}],"session_crons":[]}`)
	res = k.PostHookRaw(token, "stop", busy)
	assert.Equal(t, "{}", string(res.Body))
	var notices int64
	require.NoError(t, k.DB.Model(&model.Notice{}).Where("user_id = ?", uid).Count(&notices).Error)
	assert.Equal(t, int64(0), notices, "在电脑前与后台未完都不产生提醒")
}

// postStopAsync 在后台发一次 Stop（追问窗口分支会把调用挂起）。
func postStopAsync(k *testkit.Kit, token string, body []byte) <-chan testkit.HookResult {
	done := make(chan testkit.HookResult, 1)
	go func() { done <- k.PostHookRaw(token, "stop", body) }()
	return done
}
