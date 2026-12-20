// 会话视图接口的黑盒用例（票 14 验收第 1 条，api.md 第 8 节）：列表的
// 状态/来源 Token/项目目录/最近活动、详情的排队指令数、事件时间线只含
// 元数据，属主隔离 404。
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

// promptSess 用 UserPromptSubmit 登记一个会话（入口记录+会话行）。
func promptSess(k *testkit.Kit, token, sessionID string) testkit.HookResult {
	return k.PostHook(token, "user-prompt-submit", map[string]any{
		"session_id": sessionID, "cwd": "/x/hermes", "prompt": "修一下测试",
	})
}

// sessionsList 拉会话列表，返回条目与 meta。
func sessionsList(t *testing.T, k *testkit.Kit, token, query string) ([]map[string]any, map[string]any) {
	t.Helper()
	st, env := k.DoJSON("GET", "/api/v1/sessions"+query, token, nil)
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	var data struct {
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &data))
	return data.Items, env.Meta
}

func TestSessionsFlow_ListDetailEvents(t *testing.T) {
	k := testkit.New(t)
	token := k.NewUser("sess-view@example.com", "password-123")
	apiToken := k.CreateAPIToken("会话机器")

	res := promptSess(k, apiToken, "sess-view-1")
	require.Equal(t, http.StatusOK, res.Status, "%s", res.Body)

	items, meta := sessionsList(t, k, token, "")
	require.Len(t, items, 1)
	require.NotNil(t, meta)
	assert.Equal(t, float64(1), meta["total"], "meta 带总数")
	row := items[0]
	assert.Equal(t, "running", row["state"])
	assert.Equal(t, "会话机器", row["token_name"], "来源 Token")
	assert.Equal(t, "hermes", row["project_name"], "项目目录的最后一段")
	assert.Equal(t, "/x/hermes", row["cwd"])
	require.Contains(t, row, "last_event_at")
	require.Contains(t, row, "created_at")

	// title：没有自定义标题时是空串（票 P2-02）。
	assert.Equal(t, "", row["title"])

	// session_key（票 15）：会话视图带 claude 会话键——web 工作台的分叉
	// 续开按它调 POST /agent/sessions/resume（服务端按会话键反查源行）。
	assert.Equal(t, "sess-view-1", row["session_key"], "列表条目带 claude 会话键")

	// 详情：排队指令数从 0 到 1。
	sessID := row["id"].(string)
	detail := sessionDetail(t, k, token, sessID)
	assert.Equal(t, float64(0), detail["queued_instructions"])
	assert.Equal(t, "sess-view-1", detail["session_key"], "详情同样带 claude 会话键")
	// 票 65：详情带只读跟随字段（普通本机行缺省 false / null）。
	assert.Equal(t, false, detail["view_only"])
	assert.Nil(t, detail["follow_session_id"])
	// 票 67：本机行详情带插话块——enabled=true、本机行就是自身；没有挂起。
	interject := detail["interject"].(map[string]any)
	assert.Equal(t, true, interject["enabled"])
	assert.Equal(t, sessID, interject["local_session_id"])
	assert.Equal(t, "running", interject["state"])
	assert.Nil(t, interject["hold_until"])
	assert.Nil(t, interject["hold_notice_id"])

	st, env := k.PostJSON("/api/v1/sessions/"+sessID+"/instructions",
		map[string]string{"body": "把测试补完"})
	require.Equal(t, http.StatusCreated, st, "%+v", env.Error)

	detail = sessionDetail(t, k, token, sessID)
	assert.Equal(t, float64(1), detail["queued_instructions"], "排队中的指令数")

	// 自定义标题落库后在列表与详情展示（票 P2-02）。
	titled := k.PostHook(apiToken, "user-prompt-submit", map[string]any{
		"session_id": "sess-view-1", "cwd": "/x/hermes", "session_title": "修复登录页",
	})
	require.Equal(t, http.StatusOK, titled.Status, "%s", titled.Body)
	items, _ = sessionsList(t, k, token, "")
	assert.Equal(t, "修复登录页", items[0]["title"], "列表展示自定义标题")
	detail = sessionDetail(t, k, token, sessID)
	assert.Equal(t, "修复登录页", detail["title"], "详情展示自定义标题")

	// state 过滤：running 命中、idle 不命中。
	items, _ = sessionsList(t, k, token, "?state=running")
	assert.Len(t, items, 1)
	items, _ = sessionsList(t, k, token, "?state=idle")
	assert.Empty(t, items)

	// 非法 state：400。
	st, _ = k.DoJSON("GET", "/api/v1/sessions?state=bogus", token, nil)
	assert.Equal(t, http.StatusBadRequest, st)

	// 事件时间线：只含元数据（入口记录），不含载荷内容。
	st, env = k.DoJSON("GET", "/api/v1/sessions/"+sessID+"/events", token, nil)
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	var events struct {
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &events))
	// 两条 UserPromptSubmit：首次登记与带自定义标题的那次（票 P2-02）。
	require.Len(t, events.Items, 2)
	ev := events.Items[0]
	assert.Equal(t, "UserPromptSubmit", ev["event"])
	assert.Equal(t, "passed", ev["outcome"])
	for _, key := range []string{"id", "http_status", "latency_ms", "request_id", "created_at"} {
		require.Contains(t, ev, key)
	}
	raw, err := json.Marshal(events.Items)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "prompt", "时间线不含载荷内容")

	// 未知会话 404。
	st, _ = k.DoJSON("GET", "/api/v1/sessions/00000000-0000-0000-0000-000000000000", token, nil)
	assert.Equal(t, http.StatusNotFound, st)
}

// TestSessionsFlow_OwnerIsolation 别人的会话一律 404（不泄露存在）。
func TestSessionsFlow_OwnerIsolation(t *testing.T) {
	k := testkit.New(t)
	ownerToken := k.NewUser("sess-owner@example.com", "password-123")
	ownerAPIToken := k.CreateAPIToken("属主机")
	res := promptSess(k, ownerAPIToken, "sess-owner-1")
	require.Equal(t, http.StatusOK, res.Status, "%s", res.Body)

	items, _ := sessionsList(t, k, ownerToken, "")
	require.Len(t, items, 1)
	sessID := items[0]["id"].(string)

	k.NewUser("sess-other@example.com", "password-123")
	for _, path := range []string{
		"/api/v1/sessions/" + sessID,
		"/api/v1/sessions/" + sessID + "/events",
	} {
		st, _ := k.DoJSON("GET", path, k.Token, nil)
		assert.Equal(t, http.StatusNotFound, st, path)
	}
}

// sessionDetail 拉会话详情。
func sessionDetail(t *testing.T, k *testkit.Kit, token, id string) map[string]any {
	t.Helper()
	st, env := k.DoJSON("GET", "/api/v1/sessions/"+id, token, nil)
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	var data map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &data))
	return data
}

// TestSessionViews_DetailFieldsAndListExcludesFollowRows 票 65：本机对话详情
// 带跟随行 ID；只读跟随行详情 view_only=true、follow_session_id=null；列表
// 任何 state 都不含只读跟随行。
func TestSessionViews_DetailFieldsAndListExcludesFollowRows(t *testing.T) {
	k := testkit.New(t)
	const email = "sess-follow@example.com"
	token := k.NewUser(email, "password-123")
	userID := userIDByEmail(t, k, email)

	hooksPlain := k.CreateAPIToken("本机 hook")

	status, env := k.PostJSON("/api/v1/tokens", map[string]any{"name": "远程代理", "purpose": "agent"})
	require.Equal(t, http.StatusCreated, status, "%+v", env.Error)
	var created struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &created))
	agentTokenID := agentTokenRowID(t, k, created.Token[len("hermes_"):][:12])

	res := promptSess(k, hooksPlain, "sess-view-follow-1")
	require.Equal(t, http.StatusOK, res.Status, "%s", res.Body)
	var local model.ClaudeSession
	require.NoError(t, k.DB.Where("session_key = ?", "sess-view-follow-1").First(&local).Error)

	// 直接播种一条只读跟随行（绕过代理 WS）：建行即 ended、view_only=true。
	now := time.Now().UTC()
	follow := &model.ClaudeSession{
		ID: "row-follow-view-1", UserID: userID, APITokenID: agentTokenID,
		SessionKey: local.SessionKey, CWD: local.CWD, ProjectName: local.ProjectName,
		State: model.ClaudeSessionStateEnded, EndedAt: &now,
		FirstSeenAt: now, CreatedAt: now, ViewOnly: true, FollowsSessionID: local.ID,
	}
	require.NoError(t, k.DB.Create(follow).Error)

	// 列表任何 state 都不含只读跟随行。
	items, meta := sessionsList(t, k, token, "")
	require.Len(t, items, 1, "只读跟随行不进列表")
	assert.Equal(t, local.ID, items[0]["id"])
	assert.Equal(t, float64(1), meta["total"])
	endedItems, _ := sessionsList(t, k, token, "?state=ended")
	assert.Empty(t, endedItems, "state=ended 也不含只读跟随行")

	// 本机行详情：view_only=false，follow_session_id 是跟随行 ID；插话块
	// enabled=true（票 67）。
	localDetail := sessionDetail(t, k, token, local.ID)
	assert.Equal(t, false, localDetail["view_only"])
	assert.Equal(t, "row-follow-view-1", localDetail["follow_session_id"])
	assert.Equal(t, true, localDetail["interject"].(map[string]any)["enabled"])

	// 跟随行详情：view_only=true，follow_session_id 为 null；插话块同键有
	// 本机行 → enabled=true、指向本机行（票 67）。
	followDetail := sessionDetail(t, k, token, "row-follow-view-1")
	assert.Equal(t, true, followDetail["view_only"])
	assert.Nil(t, followDetail["follow_session_id"])
	followInterject := followDetail["interject"].(map[string]any)
	assert.Equal(t, true, followInterject["enabled"])
	assert.Equal(t, local.ID, followInterject["local_session_id"])
}
