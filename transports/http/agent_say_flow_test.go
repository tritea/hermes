// 统一发话端点 POST /agent/conversations/{id}/say 的黑盒用例（票 73）：
// 门槛（401 / 403 step_up_required）、属主 404、200 包络 {route, instruction}
// 的 null 与对象两种形态、帧只用对应的签名信封、指令落本机行与服务器审计，
// 以及与发起动作共享每用户限流桶。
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

const missingSayRow = "00000000-0000-0000-0000-000000000000"

// sayPath 拼统一发话路径。
func sayPath(id string) string {
	return "/api/v1/agent/conversations/" + id + "/say"
}

// postSay 发一次统一发话请求。
func postSay(k *testkit.Kit, token, id string, body map[string]any) (int, testkit.Envelope) {
	return k.DoJSON(http.MethodPost, sayPath(id), token, body)
}

// sayAuthBody 拼一份形状完整的签名信封请求体（服务器只验形状）。
func sayAuthBody(deviceID string) map[string]any {
	return map[string]any{"device_id": deviceID, "ts": 1730000000, "nonce": "n-" + deviceID, "sig": "s-" + deviceID}
}

// sayData 是 200 回应的 data 视图。
type sayData struct {
	Route       string `json:"route"`
	Instruction *struct {
		ID           string  `json:"id"`
		Body         string  `json:"body"`
		Status       string  `json:"status"`
		CreatedVia   string  `json:"created_via"`
		OnStop       bool    `json:"on_stop"`
		OnPrompt     bool    `json:"on_prompt"`
		CreatedAt    string  `json:"created_at"`
		DeliveredAt  *string `json:"delivered_at"`
		DeliveredVia string  `json:"delivered_via"`
	} `json:"instruction"`
}

// TestAgentSay_StepUp 邮箱安全验证未解锁：403 step_up_required；解锁后放行
// 到业务层；上锁后立刻重新拦截。
func TestAgentSay_StepUp(t *testing.T) {
	k := stepUpKit(t)
	access := k.NewUser("agent-say-stepup@example.com", "pw-12345678")
	body := map[string]any{"text": "hi"}

	st, env := postSay(k, access, missingSayRow, body)
	require.Equal(t, http.StatusForbidden, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeStepUpRequired, env.Error.Code)

	code := sendStepUpCode(t, k)
	st, env = k.PostJSON("/api/v1/auth/step-up/verify", map[string]string{"code": code})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	// 解锁后不再被门拦：未知行到业务层 404。
	st, env = postSay(k, access, missingSayRow, body)
	require.Equal(t, http.StatusNotFound, st, "%+v", env.Error)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeNotFound, env.Error.Code)

	st, _ = k.DoJSON(http.MethodPost, "/api/v1/auth/step-up/lock", access, nil)
	require.Equal(t, http.StatusNoContent, st)
	st, env = postSay(k, access, missingSayRow, body)
	require.Equal(t, http.StatusForbidden, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeStepUpRequired, env.Error.Code)
}

// TestAgentSay_Flow 统一发话 HTTP 全链路：登录/邮箱验证门槛、属主 404、400、
// web_direct（instruction=null、帧只用 send_auth）、local_running 立即送达
// （instruction 对象、delivered/inbox、审计）、local_running 老代理回退排队
// （instruction queued）、帧只用 interject_auth。
func TestAgentSay_Flow(t *testing.T) {
	k := stepUpKit(t)
	const email = "agent-say-flow@example.com"
	access := k.NewUser(email, "pw-12345678")

	// 未登录 401（在解锁之前验证也一样）。
	st, _ := postSay(k, "", missingSayRow, map[string]any{"text": "hi"})
	require.Equal(t, http.StatusUnauthorized, st)

	// 建 purpose=agent 的接入码与统一发话同属高危操作：先过邮箱安全验证。
	code := sendStepUpCode(t, k)
	st, env := k.PostJSON("/api/v1/auth/step-up/verify", map[string]string{"code": code})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	st, env = k.PostJSON("/api/v1/tokens", map[string]any{"name": "远程代理", "purpose": "agent"})
	require.Equal(t, http.StatusCreated, st, "%+v", env.Error)
	var created struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &created))
	plain := created.Token
	publicID := plain[len("hermes_"):][:12]
	tokenID := agentTokenRowID(t, k, publicID)
	userID := userIDByEmail(t, k, email)

	hooksPlain := k.CreateAPIToken("本机 hook")
	hooksTokenID := agentTokenRowID(t, k, hooksPlain[len("hermes_"):][:12])

	const (
		webKey   = "sess-say-web"
		localKey = "sess-say-local"
	)
	now := time.Now().UTC()
	// 网页在跑的对话：只有一条代理行（running）。
	seedConversationSession(t, k, model.ClaudeSession{
		ID: "row-say-web", UserID: userID, APITokenID: tokenID,
		SessionKey: webKey, CWD: remoteFolder, ProjectName: "demo",
		State: model.ClaudeSessionStateRunning,
	})
	// 电脑在跑的对话：本机主行 + 只读跟随行（归并成一条，规范行是跟随行）。
	seedConversationSession(t, k, model.ClaudeSession{
		ID: "local-say-row", UserID: userID, APITokenID: hooksTokenID,
		SessionKey: localKey, CWD: remoteFolder, ProjectName: "demo",
		State: model.ClaudeSessionStateRunning,
	})
	seedConversationSession(t, k, model.ClaudeSession{
		ID: "row-say-follow", UserID: userID, APITokenID: tokenID,
		SessionKey: localKey, CWD: remoteFolder, ProjectName: "demo",
		State: model.ClaudeSessionStateEnded, EndedAt: &now,
		ViewOnly: true, FollowsSessionID: "local-say-row",
	})
	// 别人的行：属主隔离 404。
	seedConversationSession(t, k, model.ClaudeSession{
		ID: "row-say-foreign", UserID: "user-foreign", APITokenID: tokenID,
		SessionKey: "sess-say-foreign", CWD: remoteFolder, ProjectName: "demo",
		State: model.ClaudeSessionStateIdle,
	})

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	// —— web_direct：网页行在跑，直写网页行，回应 instruction=null ——
	st, env = postSay(k, access, "row-say-web", map[string]any{
		"text":           "  网页这边发  ",
		"send_auth":      sayAuthBody("dev-send"),
		"interject_auth": sayAuthBody("dev-interject"),
	})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	assert.True(t, env.Success)
	// instruction 键存在且为 JSON null。
	var raw map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &raw))
	val, hasInstruction := raw["instruction"]
	assert.True(t, hasInstruction, "回应恒带 instruction 键")
	assert.Nil(t, val, "网页路径 instruction 为 null")
	var webData sayData
	require.NoError(t, json.Unmarshal(env.Data, &webData))
	assert.Equal(t, model.SayRouteWebDirect, webData.Route)
	assert.Nil(t, webData.Instruction)

	f, err := readCommandFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "message.send", f.Type, "网页路径下发 message.send")
	assert.Equal(t, "row-say-web", f.SessionRowID, "帧挂网页行")
	assert.Equal(t, webKey, f.ClaudeSessionID)
	assert.Equal(t, "网页这边发", f.Text, "正文首尾已 trim")
	require.NotNil(t, f.Auth, "帧带签名信封")
	assert.Equal(t, "dev-send", f.Auth.DeviceID, "网页路径的 auth 是 send_auth")
	assert.NotEqual(t, "dev-interject", f.Auth.DeviceID, "interject_auth 不进帧")

	// —— local_running：代理写进收件箱回 delivered_via=inbox → route=inbox ——
	done := make(chan rawResult, 1)
	go func() {
		done <- doRawJSON(k, http.MethodPost, sayPath("row-say-follow"), access, map[string]any{
			"text":             "  马上继续  ",
			"local_session_id": "local-say-row",
			"send_auth":        sayAuthBody("dev-send"),
			"interject_auth":   sayAuthBody("dev-interject"),
		})
	}()
	f, err = readCommandFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "instruction.interject", f.Type, "指令路径下发 instruction.interject")
	assert.Equal(t, "local-say-row", f.SessionRowID, "帧挂解析出的本机行")
	assert.Equal(t, localKey, f.ClaudeSessionID)
	assert.Equal(t, "马上继续", f.Text)
	assert.False(t, f.HookOnly, "电脑在跑（非值守挂起）：hook_only=false")
	require.NotNil(t, f.Auth, "帧带签名信封")
	assert.Equal(t, "dev-interject", f.Auth.DeviceID, "指令路径的 auth 是 interject_auth")
	assert.NotEqual(t, "dev-send", f.Auth.DeviceID, "send_auth 不进帧")
	require.NotEmpty(t, f.RequestID)
	writeAgentFrame(t, ws, agentFrame{
		Type: "instruction.result", Seq: 2, SessionRowID: "local-say-row",
		RequestID: f.RequestID, DeliveredVia: "inbox",
	})
	res := <-done
	env = decodeEnvelope(t, res)
	require.Equal(t, http.StatusOK, res.status, "%+v", env.Error)
	var inbox sayData
	require.NoError(t, json.Unmarshal(env.Data, &inbox))
	assert.Equal(t, model.SayRouteInbox, inbox.Route)
	require.NotNil(t, inbox.Instruction, "指令路径指令为对象")
	assert.NotEmpty(t, inbox.Instruction.ID)
	assert.Equal(t, "马上继续", inbox.Instruction.Body)
	assert.Equal(t, model.InstructionStatusDelivered, inbox.Instruction.Status)
	assert.Equal(t, model.InstructionDeliveredViaInbox, inbox.Instruction.DeliveredVia)
	assert.NotNil(t, inbox.Instruction.DeliveredAt, "立即送达带 delivered_at")
	assert.Equal(t, model.InstructionViaWeb, inbox.Instruction.CreatedVia)
	assert.True(t, inbox.Instruction.OnStop)
	assert.False(t, inbox.Instruction.OnPrompt)

	// 指令落在本机行；服务器审计一条 instruction.created（不含正文）。
	var row model.Instruction
	require.NoError(t, k.DB.Where("id = ?", inbox.Instruction.ID).First(&row).Error)
	assert.Equal(t, "local-say-row", row.ClaudeSessionID, "指令挂在本机行，不是跟随行")
	assert.Equal(t, model.InstructionStatusDelivered, row.Status)
	assert.Equal(t, model.InstructionDeliveredViaInbox, row.DeliveredVia)
	var audits int64
	require.NoError(t, k.DB.Model(&model.AuditEntry{}).
		Where("action = ? AND target_id = ?", model.AuditInstructionCreated, "local-say-row").
		Count(&audits).Error)
	assert.Equal(t, int64(1), audits, "指令路径审计一条 instruction.created")
	var auditRow model.AuditEntry
	require.NoError(t, k.DB.Where("action = ?", model.AuditInstructionCreated).
		Order("created_at DESC").Limit(1).First(&auditRow).Error)
	assert.Equal(t, "interject", auditRow.Meta["via"])
	assert.Equal(t, "inbox", auditRow.Meta["delivered_via"])
	auditRaw, err := json.Marshal(auditRow)
	require.NoError(t, err)
	assert.NotContains(t, string(auditRaw), "马上继续", "正文不进审计")

	// —— local_running 老代理回执（无 delivered_via）→ route=queued ——
	done = make(chan rawResult, 1)
	go func() {
		done <- doRawJSON(k, http.MethodPost, sayPath("row-say-follow"), access, map[string]any{
			"text":           "排队做",
			"interject_auth": sayAuthBody("dev-interject"),
		})
	}()
	f, err = readCommandFrameWithin(t, ws, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "instruction.interject", f.Type)
	assert.Equal(t, "local-say-row", f.SessionRowID)
	require.NotNil(t, f.Auth)
	assert.Equal(t, "dev-interject", f.Auth.DeviceID)
	writeAgentFrame(t, ws, agentFrame{
		Type: "instruction.result", Seq: 3, SessionRowID: "local-say-row", RequestID: f.RequestID,
	})
	res = <-done
	env = decodeEnvelope(t, res)
	require.Equal(t, http.StatusOK, res.status, "%+v", env.Error)
	var queued sayData
	require.NoError(t, json.Unmarshal(env.Data, &queued))
	assert.Equal(t, model.SayRouteQueued, queued.Route)
	require.NotNil(t, queued.Instruction)
	assert.Equal(t, model.InstructionStatusQueued, queued.Instruction.Status)
	assert.Nil(t, queued.Instruction.DeliveredAt, "排队指令没有 delivered_at")
	assert.True(t, queued.Instruction.OnStop)
	assert.False(t, queued.Instruction.OnPrompt)

	// —— 属主隔离 404、400 校验 ——
	st, env = postSay(k, access, "row-say-foreign", map[string]any{"text": "hi"})
	require.Equal(t, http.StatusNotFound, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeNotFound, env.Error.Code)

	st, env = postSay(k, access, "row-say-foreign", map[string]any{"text": ""})
	require.Equal(t, http.StatusBadRequest, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeValidationFailed, env.Error.Code)

	st, env = postSay(k, access, "row-say-web", map[string]any{
		"text":      "hi",
		"send_auth": map[string]any{"device_id": "dev-only"},
	})
	require.Equal(t, http.StatusBadRequest, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeValidationFailed, env.Error.Code)
}

// TestAgentSay_RateLimited 统一发话挂每用户发起动作限流桶：与
// POST /agent/sessions/interject 共享同一桶（先插话耗尽桶，say 立即 429）；
// 另一用户的桶独立。
func TestAgentSay_RateLimited(t *testing.T) {
	cfg := testkit.NewTestConfig(t)
	cfg.Agent.RateLimitPerMinute = 1
	cfg.Agent.RateLimitBurst = 1
	k := testkit.New(t, testkit.Options{Cfg: cfg})
	accessA, _, _, _, _ := newAgentUser(t, k, "say-rate-a@example.com")
	accessB, _, _, _, _ := newAgentUser(t, k, "say-rate-b@example.com")

	// A 先发一笔插话（同为“发起动作”，消耗共享桶；行不存在不阻止它消耗桶）。
	st, _ := postInterject(k, accessA, map[string]any{
		"session_id": missingSayRow, "agent_id": "nobody", "text": "hi",
	})
	require.NotEqual(t, http.StatusTooManyRequests, st, "第一笔发起动作不触发限流")

	// A 的统一发话立刻 429（共享桶已耗尽）。
	st, env := postSay(k, accessA, missingSayRow, map[string]any{"text": "hi"})
	require.Equal(t, http.StatusTooManyRequests, st, "共享桶已耗尽应 429")
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeRateLimited, env.Error.Code)
	_, hasRetry := env.Meta["retry_after"]
	assert.True(t, hasRetry, "429 带 meta.retry_after")

	// B 的桶独立：第一笔 say 不被限流；它消耗后同桶的插话也 429。
	st, _ = postSay(k, accessB, missingSayRow, map[string]any{"text": "hi"})
	require.NotEqual(t, http.StatusTooManyRequests, st, "另一用户的桶独立")
	st, env = postInterject(k, accessB, map[string]any{
		"session_id": missingSayRow, "agent_id": "nobody", "text": "hi",
	})
	require.Equal(t, http.StatusTooManyRequests, st, "say 与插话共享每用户桶")
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeRateLimited, env.Error.Code)
}
