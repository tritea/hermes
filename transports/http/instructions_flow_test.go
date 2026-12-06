// 指令接口的黑盒用例：真实路由、真实装配、临时库、假时钟。
// 链路：登记会话（hook）→ 下指令 → 提交提示词 → additionalContext →
// delivered 状态与事件（api.md 第 4、8、9 节）。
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

// instructionSession 登记一个会话（UserPromptSubmit），返回会话行 ID。
func instructionSession(t *testing.T, k *testkit.Kit, token, sessionKey string) string {
	t.Helper()
	res := k.PostHookRaw(token, "user-prompt-submit",
		[]byte(`{"session_id":"`+sessionKey+`","cwd":"e:\\x\\flow-demo"}`))
	require.Equal(t, http.StatusOK, res.Status)
	var row model.ClaudeSession
	require.NoError(t, k.DB.Where("session_key = ?", sessionKey).First(&row).Error)
	return row.ID
}

// instructionOf 解析包络 data 里的指令对象。
type instructionOf struct {
	ID           string  `json:"id"`
	Body         string  `json:"body"`
	Status       string  `json:"status"`
	CreatedVia   string  `json:"created_via"`
	OnStop       bool    `json:"on_stop"`
	OnPrompt     bool    `json:"on_prompt"`
	CreatedAt    string  `json:"created_at"`
	DeliveredAt  *string `json:"delivered_at"`
	DeliveredVia string  `json:"delivered_via"`
}

// TestInstructionsFlow_EnqueueSubmitDeliver 下指令 → 提交提示词 →
// additionalContext 含固定说明与正文 → 指令转 delivered，送达记录带
// prompt_submit 与事件 ID（验收清单第 1 条全链路）。
func TestInstructionsFlow_EnqueueSubmitDeliver(t *testing.T) {
	k := testkit.New(t)
	token := hookUser(t, k, "inst-flow@example.com")
	uid := getUserIDByEmail(t, k, "inst-flow@example.com")
	sessionID := instructionSession(t, k, token, "inst-flow-sess")

	// 下指令：201，指令对象形态（api.md 第 8 节）。明确只在下次提交
	// 提示词时送达（ADR-0008）。
	status, env := k.PostJSON("/api/v1/sessions/"+sessionID+"/instructions",
		map[string]any{"body": "把回归测试补上", "on_stop": false, "on_prompt": true})
	require.Equal(t, http.StatusCreated, status, "下指令必须 201: %+v", env.Error)
	var created instructionOf
	require.NoError(t, json.Unmarshal(env.Data, &created))
	assert.NotEmpty(t, created.ID)
	assert.Equal(t, "把回归测试补上", created.Body)
	assert.Equal(t, model.InstructionStatusQueued, created.Status)
	assert.Equal(t, model.InstructionViaWeb, created.CreatedVia)
	assert.False(t, created.OnStop)
	assert.True(t, created.OnPrompt)
	assert.NotEmpty(t, created.CreatedAt)
	assert.Nil(t, created.DeliveredAt)
	assert.Empty(t, created.DeliveredVia)

	// 提交提示词：回应带 additionalContext（固定说明加正文）。
	res := k.PostHookRaw(token, "user-prompt-submit",
		[]byte(`{"session_id":"inst-flow-sess","cwd":"e:\\x\\flow-demo"}`))
	require.Equal(t, http.StatusOK, res.Status)
	var wire struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	require.NoError(t, json.Unmarshal(res.Body, &wire), "回应必须是合法 JSON: %s", res.Body)
	assert.Equal(t, "UserPromptSubmit", wire.HookSpecificOutput.HookEventName)
	contextText := wire.HookSpecificOutput.AdditionalContext
	assert.Contains(t, contextText, "把回归测试补上")
	assert.Contains(t, contextText, "用户通过 Hermes 补充了以下指令", "固定说明在正文前面")
	assert.NotContains(t, string(res.Body), "decision", "不携带决策字段（ADR-0004）")

	// 列表：指令已 delivered，送达记录带 via 与 RFC3339 时间。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/sessions/"+sessionID+"/instructions", k.Token, nil)
	require.Equal(t, http.StatusOK, status)
	var items []instructionOf
	require.NoError(t, json.Unmarshal(env.Data, &items))
	require.Len(t, items, 1)
	assert.Equal(t, model.InstructionStatusDelivered, items[0].Status)
	assert.Equal(t, model.InstructionDeliveredViaPromptSubmit, items[0].DeliveredVia)
	require.NotNil(t, items[0].DeliveredAt)
	deliveredAt, err := time.Parse(time.RFC3339, *items[0].DeliveredAt)
	require.NoError(t, err)
	assert.True(t, deliveredAt.Equal(k.Clock.Now()), "delivered_at 是服务端时钟的 UTC 时间")

	// 落库行带入口记录 ID：delivered_event_id 指向一次 UserPromptSubmit
	// 入口记录（送达记录显示是哪次事件带走的）。
	var row model.Instruction
	require.NoError(t, k.DB.Where("id = ?", created.ID).First(&row).Error)
	assert.Equal(t, uid, row.UserID)
	var hookRow model.HookEvent
	require.NoError(t, k.DB.Where("id = ?", row.DeliveredEventID).First(&hookRow).Error,
		"delivered_event_id 必须是落库的入口记录")
	assert.Equal(t, model.HookEventUserPromptSubmit, hookRow.Event)
	assert.Equal(t, sessionID, hookRow.ClaudeSessionID)

	// 已送达的不再送达：再次提交回空回应。
	res = k.PostHookRaw(token, "user-prompt-submit",
		[]byte(`{"session_id":"inst-flow-sess","cwd":"e:\\x\\flow-demo"}`))
	require.Equal(t, http.StatusOK, res.Status)
	assert.Equal(t, "{}", string(res.Body))

	// 事件流：创建与送达各一条 instruction.updated（api.md 第 9 节）。
	evStatus, evEnv, page := k.GetEvents(k.Token, "cursor=0&wait=0")
	require.Equal(t, http.StatusOK, evStatus, "事件流必须可达: %+v", evEnv.Error)
	var instructionEvents []testkit.StreamEventView
	for _, ev := range page.Events {
		if ev.Type == string(model.UserEventInstructionUpdated) {
			instructionEvents = append(instructionEvents, ev)
		}
	}
	require.Len(t, instructionEvents, 2)
	assert.Equal(t, created.ID, instructionEvents[0].RefID)
	assert.Equal(t, model.InstructionStatusDelivered, instructionEvents[1].Payload["status"])
	assert.NotContains(t, instructionEvents[1].Payload, "expires_at", "载荷是指令对象视图")
}

// TestInstructionsFlow_CancelCancelConflict 撤销排队指令后不再送达；
// 撤销已送达的 409 conflict（验收清单第 5 条、api.md 第 2 节）。
func TestInstructionsFlow_CancelCancelConflict(t *testing.T) {
	k := testkit.New(t)
	token := hookUser(t, k, "inst-cancel@example.com")
	sessionID := instructionSession(t, k, token, "inst-cancel-sess")

	status, env := k.PostJSON("/api/v1/sessions/"+sessionID+"/instructions",
		map[string]string{"body": "撤销我"})
	require.Equal(t, http.StatusCreated, status)
	var created instructionOf
	require.NoError(t, json.Unmarshal(env.Data, &created))

	// 撤销：204。之后提交不再送达。
	status, _ = k.DoJSON(http.MethodDelete, "/api/v1/instructions/"+created.ID, k.Token, nil)
	require.Equal(t, http.StatusNoContent, status)
	res := k.PostHookRaw(token, "user-prompt-submit",
		[]byte(`{"session_id":"inst-cancel-sess","cwd":"e:\\x\\flow-demo"}`))
	assert.Equal(t, "{}", string(res.Body))

	// 再撤一次：已不在排队，409 conflict。
	status, env = k.DoJSON(http.MethodDelete, "/api/v1/instructions/"+created.ID, k.Token, nil)
	require.Equal(t, http.StatusConflict, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeConflict, env.Error.Code)

	// 未知指令：404。
	status, env = k.DoJSON(http.MethodDelete, "/api/v1/instructions/00000000-0000-0000-0000-000000000000", k.Token, nil)
	require.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, model.CodeNotFound, env.Error.Code)
}

// TestInstructionsFlow_ValidationAndScoping 正文 9000 字符上限；非属主的
// 会话 404；API Token 访问受保护接口 403；未知会话 404（api.md 第 1、2、3、8 节）。
func TestInstructionsFlow_ValidationAndScoping(t *testing.T) {
	k := testkit.New(t)
	token := hookUser(t, k, "inst-scope@example.com")
	sessionID := instructionSession(t, k, token, "inst-scope-sess")

	// 正文超长：400 validation_failed，details 里列出 body/max。
	status, env := k.PostJSON("/api/v1/sessions/"+sessionID+"/instructions",
		map[string]string{"body": strings.Repeat("字", model.InstructionBodyMaxChars+1)})
	require.Equal(t, http.StatusBadRequest, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeValidationFailed, env.Error.Code)
	require.NotNil(t, env.Error.Details)
	assert.Equal(t, "body", env.Error.Details[0].Field)
	assert.Equal(t, "max", env.Error.Details[0].Rule)

	// 空正文：绑定层就拒绝。
	status, _ = k.PostJSON("/api/v1/sessions/"+sessionID+"/instructions", map[string]string{})
	assert.Equal(t, http.StatusBadRequest, status)

	// 未知会话：404。
	status, env = k.PostJSON("/api/v1/sessions/00000000-0000-0000-0000-000000000000/instructions",
		map[string]string{"body": "x"})
	require.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, model.CodeNotFound, env.Error.Code)

	// 非属主：另一个用户对别人的会话下指令、查列表都按 404。
	otherAccess := k.NewUser("inst-scope-b@example.com", "password-123")
	status, env = k.PostJSONWithToken("/api/v1/sessions/"+sessionID+"/instructions",
		map[string]string{"body": "越权"}, otherAccess)
	require.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, model.CodeNotFound, env.Error.Code)

	status, env = k.DoJSON(http.MethodGet, "/api/v1/sessions/"+sessionID+"/instructions", otherAccess, nil)
	require.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, model.CodeNotFound, env.Error.Code)

	// API Token 访问受保护接口：403 forbidden（api.md 第 3 节）。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/sessions/"+sessionID+"/instructions", token, nil)
	require.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, model.CodeForbidden, env.Error.Code)
}

// TestInstructionsFlow_ExpiryByClock 超过有效期（默认 72 小时）后失效：
// 列表如实标 expired，提交提示词带不走（验收清单：过期后失效）。
func TestInstructionsFlow_ExpiryByClock(t *testing.T) {
	k := testkit.New(t)
	token := hookUser(t, k, "inst-expiry@example.com")
	sessionID := instructionSession(t, k, token, "inst-expiry-sess")

	status, _ := k.PostJSON("/api/v1/sessions/"+sessionID+"/instructions",
		map[string]string{"body": "过期前下的指令"})
	require.Equal(t, http.StatusCreated, status)

	// 推进到过期之后：列表把过期登记出来。Access Token 的有效期只有 2 小时，
	// 推进后重新登录拿新令牌（同一用户同一口令）。
	k.Clock.Advance(73 * time.Hour)
	loginStatus, _ := k.Login("inst-expiry@example.com", "password-123")
	require.Equal(t, http.StatusOK, loginStatus, "推进后重新登录必须成功")
	status, env := k.DoJSON(http.MethodGet, "/api/v1/sessions/"+sessionID+"/instructions", k.Token, nil)
	require.Equal(t, http.StatusOK, status)
	var items []instructionOf
	require.NoError(t, json.Unmarshal(env.Data, &items))
	require.Len(t, items, 1)
	assert.Equal(t, model.InstructionStatusExpired, items[0].Status)

	// 提交提示词带不走过期指令：空回应。
	res := k.PostHookRaw(token, "user-prompt-submit",
		[]byte(`{"session_id":"inst-expiry-sess","cwd":"e:\\x\\flow-demo"}`))
	assert.Equal(t, "{}", string(res.Body))
}
