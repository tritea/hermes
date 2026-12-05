// 请求与决策接口的黑盒用例（票 07 验收清单）：真实路由、真实装配、
// 临时库、假时钟。hold → 决策写回挂起的调用，全链路。
package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// advanceUntilHeld 分小步推进假时钟，直到挂起的调用返回。
//
// 单次 Advance(等待窗口) 存在竞态：挂起 goroutine 在创建请求之后、注册
// 等待计时器之前还要写通知出站行与用户事件流（带视图查询），测试看到
// 请求行就立即推进时钟时，计时器可能尚未注册；之后注册的计时器按"推进
// 后"的时间起算，永远等不到触发。分步推进消除了这个窗口：每步都会
// 触发已注册的计时器，注册晚的计时器在后续步数里被追上。总推进时长由
// 实际推进量控制（墙钟上限兜底防死循环）。
func advanceUntilHeld(t *testing.T, k *testkit.Kit, held chan testkit.HookResult) []byte {
	t.Helper()
	const step = 500 * time.Millisecond
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case res := <-held:
			require.Equal(t, http.StatusOK, res.Status)
			return res.Body
		default:
		}
		k.Clock.Advance(step)
		time.Sleep(2 * time.Millisecond) // 让挂起 goroutine 跑到下一次 select
	}
	t.Fatal("假时钟推进后挂起的调用仍未返回")
	return nil
}

// decisionUser 建用户与 API Token，返回 Token 明文与属主 ID。
func decisionUser(t *testing.T, k *testkit.Kit, email string) (string, string) {
	t.Helper()
	k.NewUser(email, "password-123")
	uid := getUserIDByEmail(t, k, email)
	return k.CreateAPIToken(email + " machine"), uid
}

// bashHookBody 构造一条 Bash 的 PermissionRequest 载荷。
func bashHookBody(cmd string) string {
	return bashHookBodyFor(reqSess, cmd)
}

// bashHookBodyFor 用指定会话标识构造载荷：上限用例要多个并发会话
// （同会话的下一个入口事件会把之前的挂起标 client_gone，票 07 语义）。
func bashHookBodyFor(sess, cmd string) string {
	return `{"session_id":"` + sess + `","cwd":"/x/hermes","tool_name":"Bash","tool_input":{"command":"` + cmd + `","description":"run tests"}}`
}

const reqSess = "req-sess-1"

// startHold 在后台发起一次会被挂起的 hook 上报。
func startHold(k *testkit.Kit, token, body string) chan testkit.HookResult {
	held := make(chan testkit.HookResult, 1)
	go func() { held <- k.PostHookRaw(token, "permission-request", []byte(body)) }()
	return held
}

// requestRowOf 按会话取最新的请求行。
func requestRowOf(t *testing.T, k *testkit.Kit, userID string) model.Request {
	t.Helper()
	var row model.Request
	require.Eventually(t, func() bool {
		return k.DB.Where("user_id = ?", userID).Order("created_at DESC").First(&row).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "请求行必须出现")
	return row
}

// decideJSON 以当前登录用户提交决策，返回状态码与包络。
func decideJSON(k *testkit.Kit, requestID string, body map[string]any) (int, testkit.Envelope) {
	return k.PostJSON("/api/v1/requests/"+requestID+"/decision", body)
}

// requestDetail 拉详情并解析 data。
func requestDetail(t *testing.T, k *testkit.Kit, requestID string) map[string]any {
	t.Helper()
	status, env := k.DoJSON("GET", "/api/v1/requests/"+requestID, k.Token, nil)
	require.Equal(t, http.StatusOK, status, "详情必须成功: %+v", env.Error)
	var data map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &data))
	return data
}

// TestRequestsFlow_DecideAllow hold → allow → 挂起的调用收到 allow（票 07
// 验收清单第 1 条全链路黑盒）。
func TestRequestsFlow_DecideAllow(t *testing.T) {
	k := testkit.New(t)
	token, uid := decisionUser(t, k, "flow-allow@example.com")
	held := startHold(k, token, bashHookBody("npm test"))
	req := requestRowOf(t, k, uid)

	assert.NotEmpty(t, req.Summary)
	assert.Equal(t, model.RequestKindPermission, req.Kind)
	status, env := decideJSON(k, req.ID, map[string]any{"type": "allow"})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)

	// 决策回应带真实的回应状态（票 16：ApplyDecision 等持有调用的收尾
	// 落完 response_status 才返回，不再出现空值）。
	var decided struct {
		Status         string `json:"status"`
		ResponseStatus string `json:"response_status"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &decided))
	assert.Equal(t, model.RequestStatusApproved, decided.Status)
	assert.Equal(t, model.ResponseStatusSent, decided.ResponseStatus, "决策回应的 response_status 不为空")

	body := readHeld(t, held)
	assert.Equal(t, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}`, string(body))

	var row model.Request
	require.NoError(t, k.DB.Where("id = ?", req.ID).First(&row).Error)
	assert.Equal(t, model.RequestStatusApproved, row.Status)
	assert.Equal(t, model.ResponseStatusSent, row.ResponseStatus, "回应如实记 sent")
}

// TestRequestsFlow_DecideShapes deny 带附言 / deny 加 interrupt / handback
// 三种决策的回应形态逐字对上 api.md 第 4 节（验收清单第 2 条）。
func TestRequestsFlow_DecideShapes(t *testing.T) {
	cases := []struct {
		name string
		body map[string]any
		want string
	}{
		{"deny带附言", map[string]any{"type": "deny", "message": "换条路走"},
			`{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"换条路走"}}}`},
		{"deny加interrupt", map[string]any{"type": "deny", "interrupt": true},
			`{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","interrupt":true}}}`},
		{"handback", map[string]any{"type": "handback"},
			`{}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k := testkit.New(t)
			token, uid := decisionUser(t, k, "flow-shapes@example.com")
			held := startHold(k, token, bashHookBody("git push"))
			req := requestRowOf(t, k, uid)
			status, env := decideJSON(k, req.ID, tc.body)
			require.Equal(t, http.StatusOK, status, "%+v", env.Error)
			assert.Equal(t, tc.want, string(readHeld(t, held)))
		})
	}
}

// TestRequestsFlow_FirstAnswerWins 第二个决策 409 request_not_pending，
// 错误路径绝不返回 allow（验收清单第 6 条）。
func TestRequestsFlow_FirstAnswerWins(t *testing.T) {
	k := testkit.New(t)
	token, uid := decisionUser(t, k, "flow-first@example.com")
	held := startHold(k, token, bashHookBody("npm ci"))
	req := requestRowOf(t, k, uid)
	status, env := decideJSON(k, req.ID, map[string]any{"type": "allow"})
	require.Equal(t, http.StatusOK, status)
	status, env = decideJSON(k, req.ID, map[string]any{"type": "deny"})
	require.Equal(t, http.StatusConflict, status, "第二个决策必须 409")
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeRequestNotPending, env.Error.Code)
	assert.Equal(t, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}`, string(readHeld(t, held)))
}

// TestRequestsFlow_Expiry 假时钟推进过等待窗口：{} + expired（验收清单
// 第 3 条）。等待窗口用 §6 下限 10 秒，客户端超时放宽到 30 秒。
func TestRequestsFlow_Expiry(t *testing.T) {
	cfg := testkit.NewTestConfig(t)
	k := testkit.New(t, testkit.Options{Cfg: cfg, ClientTimeout: 30 * time.Second})
	token, uid := decisionUser(t, k, "flow-expiry@example.com")
	// 等待窗口按用户设置（§6 范围）：把该用户的设置压到下限 10 秒。
	require.NoError(t, k.DB.Model(&model.UserSettings{}).Where("user_id = ?", uid).
		Update("wait_seconds", 10).Error)
	held := startHold(k, token, bashHookBody("npm run build"))
	req := requestRowOf(t, k, uid)

	assert.Equal(t, `{}`, string(advanceUntilHeld(t, k, held)))
	var row model.Request
	require.NoError(t, k.DB.Where("id = ?", req.ID).First(&row).Error)
	assert.Equal(t, model.RequestStatusExpired, row.Status)
	assert.Equal(t, model.ResponseStatusSent, row.ResponseStatus)
}

// TestRequestsFlow_DenyOnTimeout 开启超时拒绝：deny 带预设附言 +
// denied_timeout（验收清单第 3 条后半）。
func TestRequestsFlow_DenyOnTimeout(t *testing.T) {
	cfg := testkit.NewTestConfig(t)
	k := testkit.New(t, testkit.Options{Cfg: cfg, ClientTimeout: 30 * time.Second})
	token, uid := decisionUser(t, k, "flow-timeout@example.com")
	// 等待窗口压到下限 10 秒，并开启超时拒绝（system-design 1.3）。
	require.NoError(t, k.DB.Model(&model.UserSettings{}).Where("user_id = ?", uid).
		Updates(map[string]any{"wait_seconds": 10, "deny_on_timeout": true, "deny_message": "不在电脑前，先拒绝"}).Error)

	held := startHold(k, token, bashHookBody("npm start"))
	req := requestRowOf(t, k, uid)
	body := string(advanceUntilHeld(t, k, held))
	assert.Contains(t, body, `"behavior":"deny"`)
	assert.Contains(t, body, `"message":"不在电脑前，先拒绝"`)
	var row model.Request
	require.NoError(t, k.DB.Where("id = ?", req.ID).First(&row).Error)
	assert.Equal(t, model.RequestStatusDeniedTimeout, row.Status)
	assert.Equal(t, model.DecisionViaSystem, row.DecisionVia)
}

// TestRequestsFlow_ClientCancel 对端断开：请求 client_gone，回应绝不记
// 已应用（验收清单第 5 条）。取消在途请求的 context 模拟断开。
func TestRequestsFlow_ClientCancel(t *testing.T) {
	k := testkit.New(t, testkit.Options{ClientTimeout: 30 * time.Second})
	token, uid := decisionUser(t, k, "flow-cancel@example.com")

	ctx, cancel := context.WithCancel(context.Background())
	req2, err := http.NewRequestWithContext(ctx, http.MethodPost,
		k.Base+"/api/v1/hooks/permission-request", bytes.NewReader([]byte(bashHookBody("echo cancel"))))
	require.NoError(t, err)
	req2.Header.Set("Authorization", "Bearer "+token)
	req2.Header.Set("Content-Type", "application/json")
	done := make(chan *http.Response, 1)
	go func() {
		resp, err := k.Client.Do(req2)
		if err == nil && resp != nil {
			_ = resp.Body.Close()
		}
		done <- resp
	}()
	r := requestRowOf(t, k, uid)
	time.Sleep(50 * time.Millisecond) // 挂起稳定
	cancel()
	<-done

	// 断开的登记稍后落库：轮询到 client_gone。
	var row model.Request
	require.Eventually(t, func() bool {
		return k.DB.Where("id = ?", r.ID).First(&row).Error == nil &&
			row.Status == model.RequestStatusClientGone
	}, 2*time.Second, 10*time.Millisecond, "断开后必须记 client_gone")
	assert.Equal(t, model.ResponseStatusClientGone, row.ResponseStatus, "绝不记已应用")
}

// TestRequestsFlow_NextIngestMarksClientGone 本地先处理：挂起期间同会话
// 收到下一个入口事件（Stop），旧请求转 client_gone，挂起的调用拿到 {}，
// 迟到的决策 409（验收清单第 4 条）。先提交一次提示词：会话有本地活动，
// 随后的 Stop 按在电脑前直接放行（票 11 的追问窗口不打断本用例）。
func TestRequestsFlow_NextIngestMarksClientGone(t *testing.T) {
	k := testkit.New(t)
	token, uid := decisionUser(t, k, "flow-local@example.com")
	// 本地活动先落上：真实节奏里 Stop 之前总有一次提示词提交；有了它，
	// Stop 按“在电脑前”直接放行，本用例专看 client_gone（票 07）。
	k.PostHookRaw(token, "user-prompt-submit", []byte(`{"session_id":"req-sess-1","cwd":"/x/hermes"}`))
	held := startHold(k, token, bashHookBody("npm test"))
	req := requestRowOf(t, k, uid)

	// 同会话的 Stop 到达（本地界面已处理）。
	res := k.PostHookRaw(token, "stop", []byte(`{"session_id":"req-sess-1","cwd":"/x/hermes","stop_hook_active":false,"last_assistant_message":"完成","background_tasks":[]}`))
	require.Equal(t, http.StatusOK, res.Status)
	assert.Equal(t, `{}`, string(readHeld(t, held)), "本地先处理时挂起的调用回空回应")

	var row model.Request
	require.NoError(t, k.DB.Where("id = ?", req.ID).First(&row).Error)
	assert.Equal(t, model.RequestStatusClientGone, row.Status)
	assert.Equal(t, model.ResponseStatusSent, row.ResponseStatus, "调用还连着，{} 确实写出")

	status, env := decideJSON(k, req.ID, map[string]any{"type": "allow"})
	require.Equal(t, http.StatusConflict, status)
	assert.Equal(t, model.CodeRequestNotPending, env.Error.Code)
}

// TestRequestsFlow_Ceilings 挂起上限生效：超限回 {}，入口记录标 shed，
// 不创建请求（验收清单第 7 条）。每 Token 上限用专属配置压到 2。
// 三次上报并发发起，结果与到达顺序无关：恰好两行请求、一条 shed。
func TestRequestsFlow_Ceilings(t *testing.T) {
	cfg := testkit.NewTestConfig(t)
	cfg.Hooks.MaxHoldsPerToken = 2
	k := testkit.New(t, testkit.Options{Cfg: cfg})
	token, uid := decisionUser(t, k, "flow-shed@example.com")
	helds := make([]chan testkit.HookResult, 3)
	for i := range helds {
		helds[i] = startHold(k, token, bashHookBodyFor(fmt.Sprintf("shed-sess-%d", i), "sleep 1"))
	}
	// 恰好两行 pending：上限满员。
	require.Eventually(t, func() bool {
		var n int64
		require.NoError(t, k.DB.Model(&model.Request{}).
			Where("user_id = ? AND status = ?", uid, model.RequestStatusPending).Count(&n).Error)
		return n == 2
	}, 2*time.Second, 5*time.Millisecond, "恰好两个挂起")
	// 恰好一条 shed：超限的那次立即回空回应。
	require.Eventually(t, func() bool {
		var n int64
		require.NoError(t, k.DB.Model(&model.HookEvent{}).
			Where("user_id = ? AND outcome = ?", uid, model.HookOutcomeShed).Count(&n).Error)
		return n == 1
	}, 2*time.Second, 5*time.Millisecond, "超限的上报必须标 shed")
	var n int64
	require.NoError(t, k.DB.Model(&model.Request{}).Where("user_id = ?", uid).Count(&n).Error)
	assert.Equal(t, int64(2), n, "超限的不创建请求")

	// 收尾：两条都拒绝，两个挂起的调用各自拿到拒绝回应。
	for _, id := range pendingIDs(t, k, uid) {
		st, _ := decideJSON(k, id, map[string]any{"type": "deny"})
		require.Equal(t, http.StatusOK, st)
	}
	var shedBodies, denyBodies int
	for _, ch := range helds {
		select {
		case res := <-ch:
			switch {
			case string(res.Body) == `{}`:
				shedBodies++ // 超限的那次立即回空回应
			case bytes.Contains(res.Body, []byte(`"behavior":"deny"`)):
				denyBodies++ // 两个挂起的调用拿到拒绝回应
			}
		case <-time.After(5 * time.Second):
			t.Fatal("挂起的调用没有在决策后返回")
		}
	}
	assert.Equal(t, 1, shedBodies, "恰好一次超限回空回应")
	assert.Equal(t, 2, denyBodies, "两个挂起都拿到拒绝")
}

// pendingIDs 取该用户全部 pending 请求的 ID。
func pendingIDs(t *testing.T, k *testkit.Kit, uid string) []string {
	t.Helper()
	var ids []string
	require.NoError(t, k.DB.Model(&model.Request{}).
		Where("user_id = ? AND status = ?", uid, model.RequestStatusPending).
		Pluck("id", &ids).Error)
	return ids
}

// TestRequestsFlow_OwnerScoping 非属主读不到别人的请求（404），
// 决策同样 404；用 API Token 提交决策被 403 拒绝（验收清单第 8 条）。
func TestRequestsFlow_OwnerScoping(t *testing.T) {
	k := testkit.New(t)
	tokenA, uidA := decisionUser(t, k, "flow-owner-a@example.com")
	held := startHold(k, tokenA, bashHookBody("npm whoami"))
	req := requestRowOf(t, k, uidA)
	tokenOfA := k.Token // A 的 Access Token（建 Token 前登录留下的）
	cleanup := func() {
		k.Token = tokenOfA
		status, _ := decideJSON(k, req.ID, map[string]any{"type": "deny"})
		require.Equal(t, http.StatusOK, status)
		readHeld(t, held)
	}

	// 用户 B：读 A 的请求 404，决策也 404（不泄露存在性）。
	k.NewUser("flow-owner-b@example.com", "password-123")
	tokenOfB := k.Token // B 的 Access Token（NewUser 切换了 k.Token）
	st, env := k.DoJSON("GET", "/api/v1/requests/"+req.ID, tokenOfB, nil)
	require.Equal(t, http.StatusNotFound, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeNotFound, env.Error.Code)
	st, env = k.PostJSONWithToken("/api/v1/requests/"+req.ID+"/decision", map[string]any{"type": "allow"}, tokenOfB)
	require.Equal(t, http.StatusNotFound, st, "非属主决策 404")
	_ = env

	// 用 A 的 API Token（hermes_ 前缀）调用决策接口：403 forbidden。
	st, env = k.PostJSONWithToken("/api/v1/requests/"+req.ID+"/decision", map[string]any{"type": "allow"}, tokenA)
	require.Equal(t, http.StatusForbidden, st, "API Token 不能做决策")
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeForbidden, env.Error.Code)

	cleanup() // 回到 A 收尾挂起
}

// TestRequestsFlow_AnsweredQuestion 提问代答全链路：answer 决策写回
// allow+updatedInput（api.md 第 4 节 answered 形态）。
func TestRequestsFlow_AnsweredQuestion(t *testing.T) {
	k := testkit.New(t)
	token, uid := decisionUser(t, k, "flow-answer@example.com")
	body := `{"session_id":"req-sess-1","cwd":"/x/hermes","tool_name":"AskUserQuestion",` +
		`"tool_input":{"questions":[{"question":"用哪个端口?","header":"Port",` +
		`"options":[{"label":"8080"},{"label":"3000"}],"multiSelect":false}]}}`
	held := startHold(k, token, body)
	req := requestRowOf(t, k, uid)
	assert.Equal(t, model.RequestKindQuestion, req.Kind)

	status, env := decideJSON(k, req.ID, map[string]any{
		"type":    "answer",
		"answers": map[string]any{"用哪个端口?": "8080"},
	})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	out := string(readHeld(t, held))
	assert.Contains(t, out, `"behavior":"allow"`)
	assert.Contains(t, out, `"answers":{"用哪个端口?":"8080"}`)

	data := requestDetail(t, k, req.ID)
	assert.Equal(t, "answered", data["status"])
	dec, ok := data["decision"].(map[string]any)
	require.True(t, ok, "decision 必须给出")
	assert.Equal(t, "answer", dec["type"])
}

// TestRequestsFlow_AnswersValidation answers 校验：键不是问题原文、值不是
// 选项标签都整条拒绝，请求保持 pending（api.md 第 7 节）。
func TestRequestsFlow_AnswersValidation(t *testing.T) {
	k := testkit.New(t)
	token, uid := decisionUser(t, k, "flow-ansval@example.com")
	body := `{"session_id":"req-sess-1","cwd":"/x/hermes","tool_name":"AskUserQuestion",` +
		`"tool_input":{"questions":[{"question":"继续吗?","options":[{"label":"是"},{"label":"否"}],"multiSelect":false}]}}`
	held := startHold(k, token, body)
	req := requestRowOf(t, k, uid)

	for _, bad := range []map[string]any{
		{"type": "answer", "answers": map[string]any{"不存在的题": "是"}},
		{"type": "answer", "answers": map[string]any{"继续吗?": "随便"}},
		{"type": "answer"},
		{"type": "allow"},
	} {
		st, env := decideJSON(k, req.ID, bad)
		require.Equal(t, http.StatusBadRequest, st, "%+v -> %+v", bad, env.Error)
	}

	// 合法答案仍能写回：错误路径绝不产生回应。
	status, _ := decideJSON(k, req.ID, map[string]any{"type": "answer", "answers": map[string]any{"继续吗?": "是"}})
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, string(readHeld(t, held)), `"behavior":"allow"`)
}

// TestRequestsFlow_DetailShape 详情形态：content、risk_flags、seconds_left、
// session 与 token 摘要（api.md 第 7 节）。
func TestRequestsFlow_DetailShape(t *testing.T) {
	k := testkit.New(t)
	token, uid := decisionUser(t, k, "flow-detail@example.com")
	held := startHold(k, token, bashHookBody("rm -rf /tmp/x"))
	req := requestRowOf(t, k, uid)

	data := requestDetail(t, k, req.ID)
	assert.Equal(t, "pending", data["status"])
	assert.Equal(t, "permission", data["kind"])
	assert.Equal(t, "Bash", data["tool_name"])
	assert.Equal(t, "rm -rf /tmp/x", data["summary"])
	flags, ok := data["risk_flags"].([]any)
	require.True(t, ok, "risk_flags 必须是数组")
	require.Len(t, flags, 1)
	assert.Equal(t, "recursive_delete", flags[0])
	assert.Greater(t, data["seconds_left"].(float64), float64(0), "等待窗口剩余秒数为正")
	sess, ok := data["session"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "hermes", sess["project_name"])
	tok, ok := data["token"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "flow-detail@example.com machine", tok["name"])
	content, ok := data["content"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "rm -rf /tmp/x", content["command"])

	// 列表接口：pending 默认过滤。
	st, env := k.DoJSON("GET", "/api/v1/requests", k.Token, nil)
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	var data2 struct {
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &data2))
	require.Len(t, data2.Items, 1)

	// 决策后详情给出 decision 记录。
	st, _ = decideJSON(k, req.ID, map[string]any{"type": "handback"})
	require.Equal(t, http.StatusOK, st)
	readHeld(t, held)
	data = requestDetail(t, k, req.ID)
	assert.Equal(t, "handed_back", data["status"])
	dec, ok := data["decision"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "handback", dec["type"])
	assert.Equal(t, "web", dec["via"])
}
