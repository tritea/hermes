// 指令接口下线的黑盒用例（票 70）：POST /sessions/{id}/instructions 不再
// 注册，路由兜底回 404 not_found（登录与否都一样）；列表与撤销仍可用。
package http_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// TestInstructionsRoute_CreateRemoved_LoggedIn 已登录、已验证的用户调老接口
// 也是 404 not_found（data=null），指令数不变。
func TestInstructionsRoute_CreateRemoved_LoggedIn(t *testing.T) {
	k := testkit.New(t)
	token := hookUser(t, k, "inst-route@example.com")
	sessionID := instructionSession(t, k, token, "inst-route-sess")
	before := countRows(t, k, &model.Instruction{}, "1 = 1")

	status, env := k.PostJSON("/api/v1/sessions/"+sessionID+"/instructions",
		map[string]any{"body": "不该入队", "on_stop": true, "on_prompt": false})
	require.Equal(t, http.StatusNotFound, status, "老接口不再提供")
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeNotFound, env.Error.Code)
	assert.Equal(t, "null", string(env.Data), "404 包络 data 为 null")
	assert.Equal(t, before, countRows(t, k, &model.Instruction{}, "1 = 1"), "指令数不变")
}

// TestInstructionsRoute_CreateRemoved_NoToken 不带凭证也是 404：路由不存在，
// 不先回 401。
func TestInstructionsRoute_CreateRemoved_NoToken(t *testing.T) {
	k := testkit.New(t)
	token := hookUser(t, k, "inst-route-nok@example.com")
	sessionID := instructionSession(t, k, token, "inst-route-nok-sess")
	before := countRows(t, k, &model.Instruction{}, "1 = 1")

	status, env := k.DoJSON(http.MethodPost, "/api/v1/sessions/"+sessionID+"/instructions",
		"", map[string]string{"body": "不该入队"})
	require.Equal(t, http.StatusNotFound, status, "不带凭证也是 404，不是 401")
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeNotFound, env.Error.Code)
	assert.Equal(t, before, countRows(t, k, &model.Instruction{}, "1 = 1"), "指令数不变")
}

// TestInstructionsRoute_ListAndRevokeStay 列表与撤销保留：列表 200 能看到
// 排队中的指令，撤销 204；撤销只改状态，指令行数不变。
func TestInstructionsRoute_ListAndRevokeStay(t *testing.T) {
	k := testkit.New(t)
	token := hookUser(t, k, "inst-route-stay@example.com")
	sessionID := instructionSession(t, k, token, "inst-route-stay-sess")
	instructionID := k.SeedInstruction(sessionID, "仍在排队的指令", true, false)
	before := countRows(t, k, &model.Instruction{}, "1 = 1")
	require.Equal(t, int64(1), before)

	status, env := k.DoJSON(http.MethodGet, "/api/v1/sessions/"+sessionID+"/instructions", k.Token, nil)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	var items []instructionOf
	require.NoError(t, json.Unmarshal(env.Data, &items))
	require.Len(t, items, 1)
	assert.Equal(t, instructionID, items[0].ID)
	assert.Equal(t, model.InstructionStatusQueued, items[0].Status)

	status, _ = k.DoJSON(http.MethodDelete, "/api/v1/instructions/"+instructionID, k.Token, nil)
	require.Equal(t, http.StatusNoContent, status)
	assert.Equal(t, before, countRows(t, k, &model.Instruction{}, "1 = 1"), "撤销只改状态不删行")
}
