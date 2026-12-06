// 请求历史、统计与导出的黑盒用例（P2-01）：真实路由、真实装配、临时库、
// 假时钟。覆盖筛选矩阵、stats 聚合出口、CSV 公式注入防护与属主隔离。
package http_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// historyGet 以指定凭证 GET 一个 /api/v1 下的路径并解析包络。
func historyGet(k *testkit.Kit, token, path string) (int, testkit.Envelope) {
	return k.DoJSON("GET", path, token, nil)
}

// historyItemsOf 拉列表 data.items。
func historyItemsOf(t *testing.T, k *testkit.Kit, query string) []map[string]any {
	t.Helper()
	status, env := historyGet(k, k.Token, "/api/v1/requests"+query)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	var data struct {
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &data))
	return data.Items
}

// holdAndDecide 走一次完整链路：上报一条会被挂起的请求 → 提交决策 →
// 收挂起的调用回应。返回请求行。按 session_key（payload 的 session_id）
// 定位请求行：多条请求同created_at 时“最新一行”不可靠。
func holdAndDecide(t *testing.T, k *testkit.Kit, token, uid, sessionKey, command, decision string) model.Request {
	t.Helper()
	held := startHold(k, token, bashHookBodyFor(sessionKey, command))
	req := pendingRowOf(t, k, uid, sessionKey)
	st, env := decideJSON(k, req.ID, map[string]any{"type": decision})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	readHeld(t, held)
	return req
}

// pendingRowOf 等待属主在指定会话（session_key）上的 pending 请求行。
func pendingRowOf(t *testing.T, k *testkit.Kit, uid, sessionKey string) model.Request {
	t.Helper()
	var sess model.ClaudeSession
	require.Eventually(t, func() bool {
		return k.DB.Where("user_id = ? AND session_key = ?", uid, sessionKey).First(&sess).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "会话行必须登记")
	var row model.Request
	require.Eventually(t, func() bool {
		return k.DB.Where("user_id = ? AND claude_session_id = ? AND status = ?",
			uid, sess.ID, model.RequestStatusPending).First(&row).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "pending 请求行必须出现")
	return row
}

// csvExport 以当前用户拉导出接口的原始响应体（CSV 不是包络 JSON）。
func csvExport(t *testing.T, k *testkit.Kit, query string) (int, string) {
	t.Helper()
	return csvExportWithToken(t, k, k.Token, query)
}

// csvExportWithToken 以指定凭证拉导出接口的原始响应体。
func csvExportWithToken(t *testing.T, k *testkit.Kit, token, query string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, k.Base+"/api/v1/requests/export.csv"+query, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := k.Client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw := new(strings.Builder)
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		raw.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return resp.StatusCode, raw.String()
}

// TestRequestsHistory_FiltersAndExport 全链路：四条终态 + 一条挂起，
// 逐个筛选维度断言；导出 CSV 带表头、BOM 与公式注入防护。
func TestRequestsHistory_FiltersAndExport(t *testing.T) {
	k := testkit.New(t)
	token, uid := decisionUser(t, k, "history-filter@example.com")

	allowRow := holdAndDecide(t, k, token, uid, "hist-sess-1", "npm test", "allow")
	_ = holdAndDecide(t, k, token, uid, "hist-sess-2", "git push", "handback")
	riskRow := holdAndDecide(t, k, token, uid, "hist-sess-3", "rm -rf /tmp/x", "deny")
	injectRow := holdAndDecide(t, k, token, uid, "hist-sess-4", "--version", "allow")

	items := historyItemsOf(t, k, "?status=done")
	require.Len(t, items, 4)
	first := items[0]
	assert.Contains(t, first, "content_available", "历史条目带正文可用标注")
	assert.Equal(t, true, first["content_available"], "正文未过期的行 content_available=true")

	// kind / tool_name。
	assert.Len(t, historyItemsOf(t, k, "?status=done&kind=permission"), 4)
	assert.Empty(t, historyItemsOf(t, k, "?status=done&kind=question"))
	assert.Len(t, historyItemsOf(t, k, "?status=done&tool_name=Bash"), 4)
	assert.Empty(t, historyItemsOf(t, k, "?status=done&tool_name=Grep"))

	// session_id / token_id（取自条目自身的摘要）。
	sessionID, _ := first["session"].(map[string]any)["id"].(string)
	require.NotEmpty(t, sessionID)
	assert.Len(t, historyItemsOf(t, k, "?status=done&session_id="+sessionID), 1)
	tokenID, _ := first["token"].(map[string]any)["id"].(string)
	require.NotEmpty(t, tokenID, "token.id 必须给出上报 Token 的 ID")
	assert.Len(t, historyItemsOf(t, k, "?status=done&token_id="+tokenID), 4)
	assert.Empty(t, historyItemsOf(t, k, "?status=done&token_id=ghost-token"))

	// decision_via：黑盒链路的决策都来自网页渠道。
	assert.Len(t, historyItemsOf(t, k, "?status=done&decision_via=web"), 4)
	assert.Empty(t, historyItemsOf(t, k, "?status=done&decision_via=system"))

	// q：摘要子串；LIKE 元字符按字面。
	assert.Len(t, historyItemsOf(t, k, "?status=done&q=git"), 1)
	assert.Len(t, historyItemsOf(t, k, "?status=done&q=npm"), 1)
	// "%25" 是 URL 编码的字面 %：LIKE 通配符必须按字面匹配，不得全中。
	assert.Empty(t, historyItemsOf(t, k, "?status=done&q=%25"))

	// risk：只有 rm -rf 那条命中高风险。
	riskItems := historyItemsOf(t, k, "?status=done&risk=true")
	require.Len(t, riskItems, 1)
	assert.Equal(t, riskRow.ID, riskItems[0]["id"])

	// from/to：RFC3339 闭区间；窗口推到未来则空。
	future := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	assert.Empty(t, historyItemsOf(t, k, "?status=done&from="+future))
	window := time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	assert.Len(t, historyItemsOf(t, k, "?status=done&from="+window), 4)

	// 非法参数一律 400 validation_failed。
	for _, bad := range []string{
		"?status=weird", "?kind=nope", "?decision_via=nope",
		"?risk=maybe", "?from=not-a-time", "?to=not-a-time",
		"?q=" + strings.Repeat("x", 201),
	} {
		st, env := historyGet(k, k.Token, "/api/v1/requests"+bad)
		require.Equal(t, http.StatusBadRequest, st, "%s -> %+v", bad, env.Error)
		require.NotNil(t, env.Error)
		assert.Equal(t, model.CodeValidationFailed, env.Error.Code)
	}

	// pending：默认 status=pending 的收件箱语义在历史同一条链路上。
	held := startHold(k, token, bashHookBodyFor("hist-sess-5", "sleep 1"))
	pendingRow := pendingRowOf(t, k, uid, "hist-sess-5")
	assert.Len(t, historyItemsOf(t, k, ""), 1, "缺省 status=pending")
	assert.Empty(t, historyItemsOf(t, k, "?status=pending&q=git"), "q 也能筛挂起")
	st, env := decideJSON(k, pendingRow.ID, map[string]any{"type": "deny"})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	readHeld(t, held)
	_ = pendingRow

	// CSV 导出：表头 + BOM + 公式注入防护。
	st, raw := csvExport(t, k, "?status=done")
	require.Equal(t, http.StatusOK, st)
	require.True(t, strings.HasPrefix(raw, "\xef\xbb\xbf"), "必须带 UTF-8 BOM")
	lines := strings.Split(strings.TrimPrefix(raw, "\xef\xbb\xbf"), "\r\n")
	require.GreaterOrEqual(t, len(lines), 5)
	assert.True(t, strings.HasPrefix(lines[0], "id,created_at,kind,tool_name,summary"), "表头: %s", lines[0])
	injected := false
	for _, line := range lines[1:] {
		if strings.Contains(line, "'--version") {
			injected = true
		}
	}
	assert.True(t, injected, "--version 必须带前导单引号导出（行样例: %v）", containsLine(lines, injectRow.ID))
	_ = allowRow

	st, env = historyGet(k, k.Token, "/api/v1/requests/export.csv?status=weird")
	assert.Equal(t, http.StatusBadRequest, st)
	assert.NotNil(t, env.Error)
}

// containsLine 找出包含请求 ID 的 CSV 行，便于失败信息里展示。
func containsLine(lines []string, id string) string {
	for _, line := range lines {
		if strings.Contains(line, id) {
			return line
		}
	}
	return ""
}

// TestRequestsHistory_Stats 统计出口：总数、决策构成、超时率、本地先
// 处理率与轮次近似计数（Stop 入口事件），默认范围近 7 天含住所有行。
func TestRequestsHistory_Stats(t *testing.T) {
	k := testkit.New(t)
	token, uid := decisionUser(t, k, "history-stats@example.com")

	_ = holdAndDecide(t, k, token, uid, "stats-sess-1", "npm ci", "allow")
	_ = holdAndDecide(t, k, token, uid, "stats-sess-2", "git push --force", "handback")
	// 一轮工作结束：Stop 入口事件进 hook_events（轮次的近似口径）。
	res := k.PostHookRaw(token, "stop", []byte(`{"session_id":"stats-sess-1","cwd":"/x/hermes","stop_hook_active":false,"last_assistant_message":"完成","background_tasks":[]}`))
	require.Equal(t, http.StatusOK, res.Status)

	st, env := historyGet(k, k.Token, "/api/v1/requests/stats")
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	var data map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &data))

	assert.Equal(t, float64(2), data["total"])
	assert.Equal(t, float64(0), data["pending"])
	assert.Equal(t, float64(2), data["decided"])
	byStatus, ok := data["by_status"].(map[string]any)
	require.True(t, ok, "by_status 必须给出")
	assert.Equal(t, float64(1), byStatus["approved"])
	assert.Equal(t, float64(1), byStatus["handed_back"])
	byVia, ok := data["by_decision_via"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, float64(2), byVia["web"])
	assert.Equal(t, float64(0), data["timeout_count"])
	assert.Equal(t, float64(0), data["timeout_rate"])
	assert.Equal(t, float64(0), data["local_handled_count"])
	assert.Equal(t, float64(1), data["turn_count"], "一条 Stop 计一轮（近似）")
	assert.Equal(t, true, data["turn_count_approx"], "轮次必须带近似标注")
	// meta 回显应用范围。
	require.NotNil(t, env.Meta)
	if _, ok := env.Meta["from"]; !ok {
		t.Fatalf("meta 必须回显统计范围: %+v", env.Meta)
	}

	// 带范围参数：窗口推到未来 → 全零，但不报错。
	futureTo := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	futureFrom := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	st, env = historyGet(k, k.Token, "/api/v1/requests/stats?from="+futureFrom+"&to="+futureTo)
	require.Equal(t, http.StatusOK, st)
	require.NoError(t, json.Unmarshal(env.Data, &data))
	assert.Equal(t, float64(0), data["total"])

	// 范围倒置 → 400。
	st, env = historyGet(k, k.Token, "/api/v1/requests/stats?from="+futureTo+"&to="+futureFrom)
	assert.Equal(t, http.StatusBadRequest, st)
	require.NotNil(t, env.Error)
	// 非法时间 → 400。
	st, _ = historyGet(k, k.Token, "/api/v1/requests/stats?from=nope")
	assert.Equal(t, http.StatusBadRequest, st)
}

// TestRequestsHistory_OwnerScoping 历史三出口的属主隔离：别人的列表、
// 统计与导出都看不到。
func TestRequestsHistory_OwnerScoping(t *testing.T) {
	k := testkit.New(t)
	token, uid := decisionUser(t, k, "history-owner-a@example.com")
	_ = holdAndDecide(t, k, token, uid, "owner-sess-1", "npm test", "allow")

	k.NewUser("history-owner-b@example.com", "password-123")
	tokenOfB := k.Token
	assert.Empty(t, historyItemsOf(t, k, "?status=done"), "B 的列表不含 A 的行")
	assert.Empty(t, historyItemsOf(t, k, "?status=all"), "B 的列表不含 A 的行")
	st, env := historyGet(k, tokenOfB, "/api/v1/requests/stats")
	require.Equal(t, http.StatusOK, st)
	var data map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &data))
	assert.Equal(t, float64(0), data["total"], "B 的统计不含 A 的行")
	st, raw := csvExportWithToken(t, k, tokenOfB, "?status=all")
	require.Equal(t, http.StatusOK, st)
	assert.Equal(t, 0, countCSVDataLines(raw), "B 的导出只有表头，没有 A 的行")
}

// countCSVDataLines 数 CSV 里的数据行（去掉 BOM 与表头，按行计）。
func countCSVDataLines(raw string) int {
	raw = strings.TrimPrefix(raw, "\xef\xbb\xbf")
	raw = strings.TrimRight(raw, "\r\n")
	if raw == "" {
		return 0
	}
	return len(strings.Split(raw, "\r\n")) - 1
}
