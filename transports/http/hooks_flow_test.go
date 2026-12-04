// Hook 接收接口的黑盒用例：真实路由、真实装配、临时库、假时钟。
// 载荷逐字取自 .scratch/spike/spike-log-run1.jsonl（run1 调用 #1、#10、
// #18、#30 的 raw_body，Claude Code 2.1.91 实测）。
package http_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// 四条真实载荷（逐字取自 .scratch/spike/spike-log-run1.jsonl，
// 调用 #1、#10、#30、#18 的 raw_body，Claude Code 2.1.91 实测）。
const (
	spikeUPS = `{"session_id":"e57e4a57-04fd-45dd-823f-50a2f9353c63","transcript_path":"C:\\Users\\mylum\\.claude\\projects\\e--Workspace-plugins-automail-hermes-spike\\e57e4a57-04fd-45dd-823f-50a2f9353c63.jsonl","cwd":"e:\\Workspace\\plugins\\automail\\hermes-spike","prompt_id":"d3e57a72-ea77-46ea-8517-3238abe5ed7f","permission_mode":"acceptEdits","hook_event_name":"UserPromptSubmit","prompt":"<ide_opened_file>The user opened the file e:\\Workspace\\plugins\\automail\\hermes-spike\\.claude\\settings.json in the IDE. This may or may not be related to the current task.</ide_opened_file>\n你好，只回复：收到"}`

	spikePR = `{"session_id":"e57e4a57-04fd-45dd-823f-50a2f9353c63","transcript_path":"C:\\Users\\mylum\\.claude\\projects\\e--Workspace-plugins-automail-hermes-spike\\e57e4a57-04fd-45dd-823f-50a2f9353c63.jsonl","cwd":"e:\\Workspace\\plugins\\automail\\hermes-spike","prompt_id":"8abe21fd-d45c-4419-8fb0-4c96ed273f5c","permission_mode":"acceptEdits","effort":{"level":"high"},"hook_event_name":"PermissionRequest","tool_name":"Bash","tool_input":{"command":"bash -c \"echo spike-remote\"","description":"Run echo spike-remote via explicit bash invocation"},"permission_suggestions":[{"type":"addRules","rules":[{"toolName":"Bash","ruleContent":"bash -c \"echo spike-remote\""}],"behavior":"allow","destination":"localSettings"}]}`

	spikeStop = `{"session_id":"e57e4a57-04fd-45dd-823f-50a2f9353c63","transcript_path":"C:\\Users\\mylum\\.claude\\projects\\e--Workspace-plugins-automail-hermes-spike\\e57e4a57-04fd-45dd-823f-50a2f9353c63.jsonl","cwd":"e:\\Workspace\\plugins\\automail\\hermes-spike","prompt_id":"ef348050-2c6e-491a-81b6-839045b8f6b8","permission_mode":"acceptEdits","effort":{"level":"high"},"hook_event_name":"Stop","stop_hook_active":false,"last_assistant_message":"第一轮完成","background_tasks":[],"session_crons":[]}`

	spikeEnd = `{"session_id":"e57e4a57-04fd-45dd-823f-50a2f9353c63","transcript_path":"C:\\Users\\mylum\\.claude\\projects\\e--Workspace-plugins-automail-hermes-spike\\e57e4a57-04fd-45dd-823f-50a2f9353c63.jsonl","cwd":"e:\\Workspace\\plugins\\automail\\hermes-spike","prompt_id":"f39c90a6-f7af-42c5-8754-6fc8f02a33f6","hook_event_name":"SessionEnd","reason":"other"}`
)

// hookUser 建一个用户与一条 API Token，返回 Token 明文。
func hookUser(t *testing.T, k *testkit.Kit, email string) string {
	t.Helper()
	k.NewUser(email, "password-123")
	return k.CreateAPIToken(email + " 的本机")
}

// hookRowOf 按 Token 与事件取最新一条入口记录。
func hookRowOf(t *testing.T, k *testkit.Kit, tokenID, event string) model.HookEvent {
	t.Helper()
	var row model.HookEvent
	require.NoError(t, k.DB.Where("api_token_id = ? AND event = ?", tokenID, event).
		Order("created_at DESC").First(&row).Error, "必须有 %s 的入口记录", event)
	return row
}

// sessionRowOf 取属主当前的会话行；must 为 true 时必须存在。
func sessionRowOf(t *testing.T, k *testkit.Kit, userID string, must bool) (model.ClaudeSession, bool) {
	t.Helper()
	var row model.ClaudeSession
	err := k.DB.Where("user_id = ?", userID).First(&row).Error
	if !must {
		if err != nil {
			return model.ClaudeSession{}, false
		}
		return row, true
	}
	require.NoError(t, err, "会话必须已登记")
	return row, true
}

// requireEmptyBody 断言 hook 回应就是空对象 {}。
func requireEmptyBody(t *testing.T, res testkit.HookResult) {
	t.Helper()
	require.Equal(t, http.StatusOK, res.Status)
	assert.Equal(t, "{}", string(res.Body), "不带回决定的回应是空对象")
}

// envelopeOf 解析错误回应的包络。
func envelopeOf(t *testing.T, res testkit.HookResult) testkit.Envelope {
	t.Helper()
	var env testkit.Envelope
	require.NoError(t, json.Unmarshal(res.Body, &env), "错误回应必须是包络 JSON: %s", res.Body)
	return env
}

// TestHookIngest_FourEvents 四个事件各用真实载荷到达：200 加空回应，
// 入口记录与会话登记正确（验收清单第 1 条）。
func TestHookIngest_FourEvents(t *testing.T) {
	k := testkit.New(t)
	token := hookUser(t, k, "hooks@example.com")
	uid := getUserIDByEmail(t, k, "hooks@example.com")

	// UserPromptSubmit：登记会话（运行中），更新最近本地活动。
	requireEmptyBody(t, k.PostHookRaw(token, "user-prompt-submit", []byte(spikeUPS)))
	row := hookRowOf(t, k, tokenIDOf(t, k, token), model.HookEventUserPromptSubmit)
	assert.Equal(t, model.HookOutcomePassed, row.Outcome)
	assert.Equal(t, 200, row.HTTPStatus)
	assert.NotEmpty(t, row.RequestID)
	assert.Equal(t, uid, row.UserID)

	sess, ok := sessionRowOf(t, k, uid, true)
	require.True(t, ok)
	assert.Equal(t, row.ClaudeSessionID, sess.ID, "入口记录链到登记的会话")
	assert.Equal(t, "e57e4a57-04fd-45dd-823f-50a2f9353c63", sess.SessionKey)
	assert.Equal(t, "hermes-spike", sess.ProjectName, "项目名取 cwd 最后一段")
	assert.Equal(t, `e:\Workspace\plugins\automail\hermes-spike`, sess.CWD)
	assert.Equal(t, model.ClaudeSessionStateRunning, sess.State)
	require.NotNil(t, sess.LastLocalPromptAt)
	require.NotNil(t, sess.LastEventAt)
	assert.Nil(t, sess.EndedAt)
	assert.Equal(t, uid, sess.UserID)

	// PermissionRequest：同一会话，permission_mode 落到行上。票 07 起
	// 创建请求并挂起这次调用，决策写回对应回应（验收清单第 1 条全链路）。
	k.Clock.Advance(time.Minute)
	held := make(chan testkit.HookResult, 1)
	go func() { held <- k.PostHookRaw(token, "permission-request", []byte(spikePR)) }()
	reqID := waitPendingRequest(t, k, uid)
	status, env := k.PostJSON("/api/v1/requests/"+reqID+"/decision", map[string]any{"type": "allow"})
	require.Equal(t, http.StatusOK, status, "决策必须成功: %+v", env.Error)
	prBody := readHeld(t, held)
	assert.Contains(t, string(prBody), `"behavior":"allow"`, "决策写回挂起的调用")
	rowPR := hookRowOf(t, k, tokenIDOf(t, k, token), model.HookEventPermissionRequest)
	assert.Equal(t, model.HookOutcomeHeld, rowPR.Outcome)
	assert.Equal(t, sess.ID, rowPR.ClaudeSessionID)

	sess, ok = sessionRowOf(t, k, uid, true)
	require.True(t, ok)
	assert.Equal(t, sess.ID, rowPR.ClaudeSessionID)
	assert.Equal(t, "acceptEdits", sess.PermissionMode)
	assert.Equal(t, model.ClaudeSessionStateWaiting, sess.State, "等待期间会话是 waiting")
	assert.Nil(t, sess.EndedAt)

	// Stop：一轮工作结束，会话置为 idle。
	k.Clock.Advance(time.Minute)
	requireEmptyBody(t, k.PostHookRaw(token, "stop", []byte(spikeStop)))
	rowStop := hookRowOf(t, k, tokenIDOf(t, k, token), model.HookEventStop)
	assert.Equal(t, model.HookOutcomePassed, rowStop.Outcome)
	assert.Equal(t, sess.ID, rowStop.ClaudeSessionID)

	sess, ok = sessionRowOf(t, k, uid, true)
	require.True(t, ok)
	assert.Equal(t, model.ClaudeSessionStateIdle, sess.State)
	assert.Nil(t, sess.EndedAt)

	// SessionEnd：记录时间点，但会话不进入终态。
	k.Clock.Advance(time.Minute)
	requireEmptyBody(t, k.PostHookRaw(token, "session-end", []byte(spikeEnd)))
	rowEnd := hookRowOf(t, k, tokenIDOf(t, k, token), model.HookEventSessionEnd)
	assert.Equal(t, model.HookOutcomePassed, rowEnd.Outcome)
	assert.Equal(t, sess.ID, rowEnd.ClaudeSessionID)

	sess, ok = sessionRowOf(t, k, uid, true)
	require.True(t, ok)
	require.NotNil(t, sess.EndedAt, "SessionEnd 记录结束时间点")
	assert.True(t, sess.EndedAt.Equal(k.Clock.Now()))
	assert.Equal(t, model.ClaudeSessionStateIdle, sess.State, "会话不进入终态")

	// 入口记录一共四条，全部链到同一行会话。
	var count int64
	require.NoError(t, k.DB.Model(&model.HookEvent{}).Where("user_id = ?", uid).Count(&count).Error)
	assert.Equal(t, int64(4), count)
	var sessionCount int64
	require.NoError(t, k.DB.Model(&model.ClaudeSession{}).Where("user_id = ?", uid).Count(&sessionCount).Error)
	assert.Equal(t, int64(1), sessionCount, "同一会话标识只登记一行")
}

// tokenIDOf 经 hook 鉴权路径查出 Token 记录：用明文定位（public_id 是
// 明文的中间段），供入口记录断言用。
func tokenIDOf(t *testing.T, k *testkit.Kit, plain string) string {
	t.Helper()
	// 明文形态 hermes_<public_id 12 字符>_<secret 40 字符>（pkg/crypto）。
	// base64url 里有下划线，不能按 "_" 切，按定长取。
	require.GreaterOrEqual(t, len(plain), len("hermes_")+12)
	var row model.APIToken
	require.NoError(t, k.DB.Where("public_id = ?", plain[len("hermes_"):][:12]).First(&row).Error)
	return row.ID
}

// TestHookIngest_SessionReuseAfterEnd 会话结束后再开同一 session_id：
// 同一行沿用，ended_at 清掉（验收清单第 2 条，spike FINDINGS 实测）。
func TestHookIngest_SessionReuseAfterEnd(t *testing.T) {
	k := testkit.New(t)
	token := hookUser(t, k, "reuse@example.com")
	uid := getUserIDByEmail(t, k, "reuse@example.com")

	requireEmptyBody(t, k.PostHookRaw(token, "user-prompt-submit", []byte(spikeUPS)))
	_, _ = sessionRowOf(t, k, uid, true)

	// 结束会话。
	k.Clock.Advance(time.Minute)
	requireEmptyBody(t, k.PostHookRaw(token, "session-end", []byte(spikeEnd)))
	sess, _ := sessionRowOf(t, k, uid, true)
	require.NotNil(t, sess.EndedAt)

	// /exit 后再开：同一 session_id，同一行。
	k.Clock.Advance(time.Minute)
	requireEmptyBody(t, k.PostHookRaw(token, "user-prompt-submit", []byte(spikeUPS)))
	sess, _ = sessionRowOf(t, k, uid, true)
	assert.Nil(t, sess.EndedAt, "复用会话时 ended_at 清掉")
	assert.Equal(t, model.ClaudeSessionStateRunning, sess.State)
	require.NotNil(t, sess.LastLocalPromptAt)
	assert.True(t, sess.LastLocalPromptAt.Equal(k.Clock.Now()), "最近本地活动更新到本次")
}

// TestHookIngest_LastLocalPromptAtUpdates 提交提示词推进最近本地活动时间。
func TestHookIngest_LastLocalPromptAtUpdates(t *testing.T) {
	k := testkit.New(t)
	token := hookUser(t, k, "prompt@example.com")
	uid := getUserIDByEmail(t, k, "prompt@example.com")

	requireEmptyBody(t, k.PostHookRaw(token, "user-prompt-submit", []byte(spikeUPS)))
	sess, _ := sessionRowOf(t, k, uid, true)
	require.NotNil(t, sess.LastLocalPromptAt)
	first := sess.LastLocalPromptAt

	k.Clock.Advance(5 * time.Minute)
	requireEmptyBody(t, k.PostHookRaw(token, "user-prompt-submit", []byte(spikeUPS)))
	sess, _ = sessionRowOf(t, k, uid, true)
	require.NotNil(t, sess.LastLocalPromptAt)
	assert.True(t, sess.LastLocalPromptAt.After(*first), "最近本地活动随每次提交推进")
	assert.Equal(t, model.ClaudeSessionStateRunning, sess.State)
}

// TestHookIngest_UnhandledEvents 未处理事件：200 加空回应，只记入口，
// 不登记会话（验收清单第 4 条）。
func TestHookIngest_UnhandledEvents(t *testing.T) {
	k := testkit.New(t)
	token := hookUser(t, k, "unhandled@example.com")
	uid := getUserIDByEmail(t, k, "unhandled@example.com")

	for _, event := range []string{"PreToolUse", "SessionStart", "Notification"} {
		body := `{"session_id":"e57e4a57-04fd-45dd-823f-50a2f9353c63","tool_name":"Bash"}`
		requireEmptyBody(t, k.PostHookRaw(token, event, []byte(body)))

		row := hookRowOf(t, k, tokenIDOf(t, k, token), event)
		assert.Equal(t, model.HookOutcomeUnhandled, row.Outcome, "事件 %s", event)
		assert.Equal(t, "", row.ClaudeSessionID, "事件 %s 不链会话", event)
	}

	_, ok := sessionRowOf(t, k, uid, false)
	assert.False(t, ok, "未处理事件不登记会话")
}

// TestHookIngest_FailedPayloads 畸形 JSON 与缺 session_id：200 加空回应，
// 入口记录标为 failed（验收清单第 6 条）。
func TestHookIngest_FailedPayloads(t *testing.T) {
	k := testkit.New(t)
	token := hookUser(t, k, "failed@example.com")
	uid := getUserIDByEmail(t, k, "failed@example.com")

	cases := []struct {
		name string
		body string
	}{
		{"畸形JSON", `{"session_id":"s1",`},
		{"缺session_id", `{"cwd":"/x/y","prompt":"hi"}`},
		{"session_id为空", `{"session_id":"","cwd":"/x/y"}`},
		{"非对象JSON", `123`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requireEmptyBody(t, k.PostHookRaw(token, "user-prompt-submit", []byte(tc.body)))
			row := hookRowOf(t, k, tokenIDOf(t, k, token), model.HookEventUserPromptSubmit)
			assert.Equal(t, model.HookOutcomeFailed, row.Outcome)
			assert.Equal(t, "", row.ClaudeSessionID)
		})
	}

	_, ok := sessionRowOf(t, k, uid, false)
	assert.False(t, ok, "无法处理的载荷不登记会话")
}

// TestHookIngest_BodyLimitBeforeAuth 体积上限在鉴权之前生效：
// 超大请求带坏 Token 仍然 413，不会先 401（验收清单第 5 条）。
func TestHookIngest_BodyLimitBeforeAuth(t *testing.T) {
	k := testkit.New(t)
	goodToken := hookUser(t, k, "limit@example.com")

	// 带 Content-Length 的超大请求：坏 Token 也先 413。
	res := k.PostHookOversize("hermes_AAAAAAAAAAAA_BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB", "user-prompt-submit")
	assert.Equal(t, http.StatusRequestEntityTooLarge, res.Status)
	env := envelopeOf(t, res)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodePayloadTooLarge, env.Error.Code)

	// 合法 Token 的超大请求同样 413。
	res = k.PostHookOversize(goodToken, "user-prompt-submit")
	assert.Equal(t, http.StatusRequestEntityTooLarge, res.Status)

	// 分块传输（无 Content-Length）：读取时触发上限。
	pad := strings.Repeat("字", 200_000)
	body := fmt.Sprintf(`{"session_id":"s1","prompt":%q}`, pad)
	req, err := http.NewRequest(http.MethodPost, k.Base+"/api/v1/hooks/user-prompt-submit", strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+goodToken)
	req.ContentLength = 0 // 强制 chunked
	resp, err := k.Client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Contains(t, string(raw), model.CodePayloadTooLarge)
}

// TestHookIngest_AuthFailures 没带凭证、不是 hermes_ 前缀、查无此 Token
// 都回 401 unauthorized（api.md 第 3 节）；成功上报盖上最近使用。
func TestHookIngest_AuthFailures(t *testing.T) {
	k := testkit.New(t)
	token := hookUser(t, k, "auth@example.com")

	cases := []struct {
		name  string
		token string
	}{
		{"没带凭证", ""},
		{"JWT不是API Token", "eyJhbGciOiJIUzI1NiJ9.eyJ1aWQiOiJ1MSJ9.sig"},
		{"错secret", "hermes_AAAAAAAAAAAA_BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := k.PostHookRaw(tc.token, "user-prompt-submit", []byte(spikeUPS))
			require.Equal(t, http.StatusUnauthorized, res.Status)
			env := envelopeOf(t, res)
			require.NotNil(t, env.Error)
			assert.Equal(t, model.CodeUnauthorized, env.Error.Code)
		})
	}

	// hookauth 盖章：成功上报后 last_used_at 与 last_used_ip 落到 Token 行。
	requireEmptyBody(t, k.PostHookRaw(token, "user-prompt-submit", []byte(spikeUPS)))
	var tok model.APIToken
	require.NoError(t, k.DB.Where("public_id = ?", token[len("hermes_"):][:12]).First(&tok).Error)
	require.NotNil(t, tok.LastUsedAt)
	assert.True(t, tok.LastUsedAt.Equal(k.Clock.Now()))
	assert.Equal(t, "127.0.0.1", tok.LastUsedIP)
}

// TestHookIngest_RateLimitPerToken 每个 Token 每分钟 120 次：
// 第 121 次 429，带 retry_after；一个窗口后恢复（假时钟推进）。
func TestHookIngest_RateLimitPerToken(t *testing.T) {
	k := testkit.New(t)
	token := hookUser(t, k, "ratelimit@example.com")
	uid := getUserIDByEmail(t, k, "ratelimit@example.com")

	var limited testkit.HookResult
	for i := 0; i < 121; i++ {
		res := k.PostHookRaw(token, "user-prompt-submit", []byte(spikeUPS))
		if i < 120 {
			require.Equal(t, http.StatusOK, res.Status, "第 %d 次", i+1)
			continue
		}
		limited = res
	}
	assert.Equal(t, http.StatusTooManyRequests, limited.Status)
	env := envelopeOf(t, limited)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeRateLimited, env.Error.Code)
	require.NotNil(t, env.Meta)
	assert.GreaterOrEqual(t, env.Meta["retry_after"], float64(1), "meta.retry_after 给出秒数")

	// 429 的那次没有进 ingest：入口记录只有 120 条。
	var count int64
	require.NoError(t, k.DB.Model(&model.HookEvent{}).Where("user_id = ?", uid).Count(&count).Error)
	assert.Equal(t, int64(120), count)

	// 窗口过去后恢复放行。
	k.Clock.Advance(time.Minute + time.Second)
	requireEmptyBody(t, k.PostHookRaw(token, "user-prompt-submit", []byte(spikeUPS)))
}

// TestHookIngest_OwnerScopingAcrossTokens 同一 session_key 换 Token 上报：
// 各自的会话行互不干扰，A 的事件与活动不会被 B 推进（数据属主，ADR-0005）。
func TestHookIngest_OwnerScopingAcrossTokens(t *testing.T) {
	k := testkit.New(t)
	tokenA := hookUser(t, k, "owner-a@example.com")
	uidA := getUserIDByEmail(t, k, "owner-a@example.com")

	k.NewUser("owner-b@example.com", "password-123")
	tokenB := k.CreateAPIToken("owner-b@example.com 的本机")
	uidB := getUserIDByEmail(t, k, "owner-b@example.com")

	requireEmptyBody(t, k.PostHookRaw(tokenA, "user-prompt-submit", []byte(spikeUPS)))
	sessA, ok := sessionRowOf(t, k, uidA, true)
	require.True(t, ok)

	// B 用同一个 session_id 上报：B 的会话是自己的新行。
	k.Clock.Advance(time.Minute)
	requireEmptyBody(t, k.PostHookRaw(tokenB, "user-prompt-submit", []byte(spikeUPS)))
	var sessB model.ClaudeSession
	require.NoError(t, k.DB.Where("user_id = ?", uidB).First(&sessB).Error)
	assert.NotEqual(t, sessA.ID, sessB.ID, "Token B 的会话是自己的行")
	assert.Equal(t, sessA.SessionKey, sessB.SessionKey, "同一会话标识")

	// B 的事件不推进 A 的行。
	var sessAReloaded model.ClaudeSession
	require.NoError(t, k.DB.Where("id = ?", sessA.ID).First(&sessAReloaded).Error)
	require.NotNil(t, sessAReloaded.LastLocalPromptAt)
	assert.True(t, sessAReloaded.LastLocalPromptAt.Equal(*sessA.LastLocalPromptAt), "A 的最近本地活动不被 B 推进")
	assert.Equal(t, int64(1), countRows(t, k, &model.HookEvent{}, "user_id = ?", uidA))
	assert.Equal(t, int64(1), countRows(t, k, &model.HookEvent{}, "user_id = ?", uidB))
}

// getUserIDByEmail 按邮箱查用户 ID。
func getUserIDByEmail(t *testing.T, k *testkit.Kit, email string) string {
	t.Helper()
	var row model.User
	require.NoError(t, k.DB.Where("email = ?", email).First(&row).Error)
	return row.ID
}

// countRows 数表里满足条件的行数。
func countRows(t *testing.T, k *testkit.Kit, table any, query any, args ...any) int64 {
	t.Helper()
	var count int64
	require.NoError(t, k.DB.Model(table).Where(query, args...).Count(&count).Error)
	return count
}

// waitPendingRequest 轮询到该用户出现一条 pending 请求，返回其 ID。
func waitPendingRequest(t *testing.T, k *testkit.Kit, uid string) string {
	t.Helper()
	var req model.Request
	require.Eventually(t, func() bool {
		return k.DB.Where("user_id = ? AND status = ?", uid, model.RequestStatusPending).
			First(&req).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "pending 请求必须出现")
	return req.ID
}

// readHeld 等挂起的调用返回（决策写回后应立即返回）。
func readHeld(t *testing.T, held chan testkit.HookResult) []byte {
	t.Helper()
	select {
	case res := <-held:
		require.Equal(t, http.StatusOK, res.Status)
		return res.Body
	case <-time.After(5 * time.Second):
		t.Fatal("挂起的调用没有在决策后返回")
		return nil
	}
}
