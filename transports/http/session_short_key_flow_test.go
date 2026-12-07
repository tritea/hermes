// 会话短标识的黑盒用例（票 02，spec 4.1 与第 8 节拍板）：GET /sessions、
// GET /sessions/{id} 与 request.session（REST 列表、详情与 request.created
// 事件载荷）都要带 display_name / short_key / sub_agent。拍板：短标识取
// 4 位——主会话取 session_key 末 4 字符，子代理行取 agent_id 末 4 字符；
// 子代理是独立会话行；display_name 标题优先，没有标题用项目名。只断言
// HTTP JSON，挂在哪个 Go 视图结构由实现定。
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

// shortKeyUser 建用户与 API Token，返回 Token 明文与属主 ID。
func shortKeyUser(t *testing.T, k *testkit.Kit, email string) (string, string) {
	t.Helper()
	token := hookUser(t, k, email)
	return token, getUserIDByEmail(t, k, email)
}

// sessionRowByAgent 按 (session_key, agent_id) 取会话行：唯一键的后两段，
// 属主已由 uid 限定。子代理行与主会话只差 agent_id。异步上报的行轮询等它。
func sessionRowByAgent(t *testing.T, k *testkit.Kit, uid, sessionKey, agentID string) model.ClaudeSession {
	t.Helper()
	var row model.ClaudeSession
	require.Eventually(t, func() bool {
		return k.DB.Where("user_id = ? AND session_key = ? AND agent_id = ?", uid, sessionKey, agentID).
			First(&row).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "会话行必须已登记：session_key=%s agent_id=%q", sessionKey, agentID)
	return row
}

// sessionsItemOf 拉会话列表并按会话行 ID 取条目。
func sessionsItemOf(t *testing.T, k *testkit.Kit, token, id string) map[string]any {
	t.Helper()
	items, _ := sessionsList(t, k, token, "")
	for _, item := range items {
		if item["id"] == id {
			return item
		}
	}
	t.Fatalf("会话列表里找不到 %s 的条目（共 %d 条）", id, len(items))
	return nil
}

// requestItemsOf 拉请求列表（全部状态），返回条目。
func requestItemsOf(t *testing.T, k *testkit.Kit) []map[string]any {
	t.Helper()
	st, env := k.DoJSON(http.MethodGet, "/api/v1/requests?status=all&page=1&limit=100", k.Token, nil)
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	var data struct {
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &data))
	return data.Items
}

// requestItemByID 按请求 ID 取列表条目。
func requestItemByID(t *testing.T, items []map[string]any, id string) map[string]any {
	t.Helper()
	for _, item := range items {
		if item["id"] == id {
			return item
		}
	}
	t.Fatalf("请求列表里找不到 %s 的条目（共 %d 条）", id, len(items))
	return nil
}

// requestRowBySession 轮询某会话行下的最新请求行，返回其 ID。
func requestRowBySession(t *testing.T, k *testkit.Kit, uid, sessionID string) string {
	t.Helper()
	var row model.Request
	require.Eventually(t, func() bool {
		return k.DB.Where("user_id = ? AND claude_session_id = ?", uid, sessionID).
			Order("created_at DESC").First(&row).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "请求行必须出现在会话 %s 下", sessionID)
	return row.ID
}

// TestSessionsFlow_ShortKeyFields 会话列表与详情带短标识三元组（票 02）：
// display_name 标题优先、short_key 按角色取末 4 位、sub_agent 标记子代理；
// 现有字段不回归。
func TestSessionsFlow_ShortKeyFields(t *testing.T) {
	k := testkit.New(t)
	apiToken, uid := shortKeyUser(t, k, "short-key@example.com")
	access := k.Token // REST 读用 Access Token；hook 上报才用 API Token。

	// 主会话：无标题，display_name 回退项目名。
	res := k.PostHook(apiToken, "user-prompt-submit", map[string]any{
		"session_id": "short-main-a1b2c3d4", "cwd": "/x/hermes",
	})
	require.Equal(t, http.StatusOK, res.Status, "%s", res.Body)
	// 带标题的主会话：display_name 用标题（标题优先，spec 4.1）。
	res = k.PostHook(apiToken, "user-prompt-submit", map[string]any{
		"session_id": "short-titled-e5f6g7h8", "cwd": "/x/hermes", "session_title": "修复登录页",
	})
	require.Equal(t, http.StatusOK, res.Status, "%s", res.Body)
	// 子代理行：与无标题主会话同一 session_key、agent_id 不同（拍板 2：
	// 子代理是独立会话行），短标识取 agent_id 末 4 位。
	res = k.PostHook(apiToken, "user-prompt-submit", map[string]any{
		"session_id": "short-main-a1b2c3d4", "cwd": "/x/hermes", "agent_id": "agent-99w1x2y3",
	})
	require.Equal(t, http.StatusOK, res.Status, "%s", res.Body)

	plain := sessionRowByAgent(t, k, uid, "short-main-a1b2c3d4", "")
	titled := sessionRowByAgent(t, k, uid, "short-titled-e5f6g7h8", "")
	sub := sessionRowByAgent(t, k, uid, "short-main-a1b2c3d4", "agent-99w1x2y3")

	cases := []struct {
		name     string
		row      model.ClaudeSession
		wantName string // display_name：标题优先，没有标题回退项目名
		wantKey  string // short_key：session_key / agent_id 的末 4 字符
		wantSub  bool
	}{
		{"无标题主会话", plain, "hermes", "c3d4", false},
		{"带标题主会话", titled, "修复登录页", "g7h8", false},
		{"子代理行", sub, "hermes", "x2y3", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// 列表条目：三个新字段都在，取值与会话行一致。
			item := sessionsItemOf(t, k, access, tc.row.ID)
			assert.Equal(t, tc.wantName, item["display_name"], "display_name 标题优先")
			assert.Equal(t, tc.wantKey, item["short_key"], "short_key 取标识末 4 字符")
			assert.Equal(t, tc.wantSub, item["sub_agent"], "sub_agent 标记子代理行")

			// 现有字段不回归：state、project_name、cwd 等仍在。
			assert.Equal(t, "running", item["state"])
			assert.Equal(t, "hermes", item["project_name"])
			assert.Equal(t, "/x/hermes", item["cwd"])
			assert.Equal(t, tc.row.Title, item["title"])
			assert.Equal(t, "short-key@example.com 的本机", item["token_name"])
			for _, key := range []string{"id", "state", "token_name", "title", "project_name", "cwd", "model", "last_event_at", "created_at"} {
				assert.Contains(t, item, key, "列表条目必须保留 %s 键", key)
			}

			// 详情同形：三个新字段加详情专有的键。
			detail := sessionDetail(t, k, access, tc.row.ID)
			assert.Equal(t, tc.wantName, detail["display_name"], "详情的 display_name 与列表一致")
			assert.Equal(t, tc.wantKey, detail["short_key"], "详情的 short_key 与列表一致")
			assert.Equal(t, tc.wantSub, detail["sub_agent"], "详情的 sub_agent 与列表一致")
			for _, key := range []string{"queued_instructions", "first_seen_at", "ended_at"} {
				assert.Contains(t, detail, key, "详情必须保留 %s 键", key)
			}
		})
	}
}

// TestSessionsFlow_RequestSessionShortKey request.session 带标题、短标识与
// 子代理标记（票 02）：REST 列表、详情与 request.created 事件载荷三处同形
// （cwd 保留）。子代理经 PermissionRequest 载荷的 agent_id 上报造出独立
// 会话行（票 02 的造行方式）。
func TestSessionsFlow_RequestSessionShortKey(t *testing.T) {
	k := testkit.New(t)
	token, uid := shortKeyUser(t, k, "short-req@example.com")

	// 主会话带标题登记：标题与短标识都要进请求的 session 块。
	res := k.PostHook(token, "user-prompt-submit", map[string]any{
		"session_id": "req-short-a1b2c3d4", "cwd": "/x/hermes", "session_title": "修复登录页",
	})
	require.Equal(t, http.StatusOK, res.Status, "%s", res.Body)
	main := sessionRowByAgent(t, k, uid, "req-short-a1b2c3d4", "")

	// 主会话的一次权限请求；决策后放行挂起的调用。
	heldMain := make(chan testkit.HookResult, 1)
	go func() {
		heldMain <- k.PostHookRaw(token, "permission-request", []byte(bashHookBodyFor("req-short-a1b2c3d4", "npm test")))
	}()
	reqMain := requestRowBySession(t, k, uid, main.ID)
	st, env := decideJSON(k, reqMain, map[string]any{"type": "deny"})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	readHeld(t, heldMain)

	// 子代理行：PermissionRequest 载荷直接带 agent_id。
	const subAgentID = "agent-88z9y8x7"
	heldSub := make(chan testkit.HookResult, 1)
	go func() {
		heldSub <- k.PostHookRaw(token, "permission-request", []byte(
			`{"session_id":"req-short-a1b2c3d4","agent_id":"`+subAgentID+`","cwd":"/x/hermes",`+
				`"tool_name":"Bash","tool_input":{"command":"go vet ./...","description":"vet"}}`))
	}()
	sub := sessionRowByAgent(t, k, uid, "req-short-a1b2c3d4", subAgentID)
	reqSub := requestRowBySession(t, k, uid, sub.ID)
	st, env = decideJSON(k, reqSub, map[string]any{"type": "deny"})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	readHeld(t, heldSub)

	// 列表条目：session 块带标题、短标识与子代理标记，旧字段保留。
	// （cwd 的键在列表条目仍在；它的取值走 repository 的历史投影，那里的
	// session_cwd 现状就丢在 toModelRow，与票 02 无关，不在本用例断言。）
	items := requestItemsOf(t, k)
	mainItem := requestItemByID(t, items, reqMain)
	mainSess, ok := mainItem["session"].(map[string]any)
	require.True(t, ok, "列表条目必须有 session 对象")
	assert.Equal(t, main.ID, mainSess["id"])
	assert.Equal(t, "修复登录页", mainSess["title"], "request.session 补标题")
	assert.Equal(t, "c3d4", mainSess["short_key"], "主会话的短标识取 session_key 末 4 位")
	assert.Equal(t, false, mainSess["sub_agent"])
	assert.Equal(t, "hermes", mainSess["project_name"], "旧字段不回归")
	require.Contains(t, mainSess, "cwd", "cwd 保留")
	require.Contains(t, mainSess, "state", "state 保留")

	// 详情：子代理请求的 session 块取 agent_id 末 4 位、sub_agent 为 true。
	subDetail := requestDetail(t, k, reqSub)
	subSess, ok := subDetail["session"].(map[string]any)
	require.True(t, ok, "详情必须有 session 对象")
	assert.Equal(t, sub.ID, subSess["id"])
	assert.Equal(t, "y8x7", subSess["short_key"], "子代理行的短标识取 agent_id 末 4 位")
	assert.Equal(t, true, subSess["sub_agent"])
	assert.Equal(t, "", subSess["title"], "子代理行没有标题")
	assert.Equal(t, "/x/hermes", subSess["cwd"], "详情的 cwd 取自会话行")

	// request.created 事件载荷与列表条目的 session 块同形（票 02：REST 与
	// 事件载荷两处各拼一份，必须同步改）：键集合一致，三个新字段取值一致。
	status, env, page := k.GetEvents(k.Token, "cursor=0")
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, env.Error)
	eventSessOf := func(requestID string) map[string]any {
		for _, ev := range page.Events {
			if ev.Type == string(model.UserEventRequestCreated) && ev.RefID == requestID {
				sess, _ := ev.Payload["session"].(map[string]any)
				return sess
			}
		}
		return nil
	}
	mainEventSess := eventSessOf(reqMain)
	require.NotNil(t, mainEventSess, "事件流里必须有主会话请求的 request.created")
	assert.ElementsMatch(t, keysOf(mainSess), keysOf(mainEventSess),
		"request.created 的 session 块键集合必须与列表条目一致")
	assert.Equal(t, mainSess["title"], mainEventSess["title"], "事件载荷的标题与 REST 一致")
	assert.Equal(t, mainSess["short_key"], mainEventSess["short_key"], "事件载荷的短标识与 REST 一致")
	assert.Equal(t, mainSess["sub_agent"], mainEventSess["sub_agent"], "事件载荷的子代理标记与 REST 一致")
	subEventSess := eventSessOf(reqSub)
	require.NotNil(t, subEventSess, "事件流里必须有子代理请求的 request.created")
	assert.ElementsMatch(t, keysOf(subSess), keysOf(subEventSess),
		"子代理请求的事件 session 块键集合必须与详情一致")
	assert.Equal(t, "y8x7", subEventSess["short_key"], "事件载荷的子代理短标识与 REST 一致")
	assert.Equal(t, true, subEventSess["sub_agent"])
}
