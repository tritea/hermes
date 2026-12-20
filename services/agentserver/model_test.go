// 模型/推理强度契约的用例（票 58）：取值语法、按上报清单的预检、代理错误
// 码到 HTTP 错误的映射。纯逻辑，不碰网络与数据库。
package agentserver_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services/agentserver"
)

func TestValidateModelSyntax(t *testing.T) {
	valid := []string{"", "default", "sonnet", "claude-opus-4-5-20251101", "A.b_c:d@e[f]-g", "x"}
	for _, id := range valid {
		t.Run("valid_"+id, func(t *testing.T) {
			assert.NoError(t, agentserver.ValidateModelSyntax(id, ""))
		})
	}
	invalid := []string{"-bad", "bad model", "default!", "中文模型", strings.Repeat("a", 129)}
	for _, id := range invalid {
		t.Run("invalid_"+id, func(t *testing.T) {
			require.Error(t, agentserver.ValidateModelSyntax(id, ""))
		})
	}
	for _, effort := range agentserver.EffortLevels {
		assert.NoError(t, agentserver.ValidateModelSyntax("sonnet", effort))
	}
	assert.NoError(t, agentserver.ValidateModelSyntax("sonnet", ""), "空 effort = 不指定")
	assert.Error(t, agentserver.ValidateModelSyntax("sonnet", "extreme"))
}

func TestCheckModelChoice(t *testing.T) {
	ann := agentserver.AnnouncedWhitelist{
		Models: []agentserver.OfferedModel{
			{ID: "default", Label: "默认"},
			{ID: "sonnet", Label: "claude-sonnet"},
		},
		Efforts: []string{"low", "high"},
	}
	assert.NoError(t, agentserver.CheckModelChoice(ann, agentserver.ModelChoice{}), "缺省不预检")
	assert.NoError(t, agentserver.CheckModelChoice(ann, agentserver.ModelChoice{Model: "sonnet", Effort: "high"}))
	assert.NoError(t, agentserver.CheckModelChoice(ann, agentserver.ModelChoice{Model: "default"}))

	err := agentserver.CheckModelChoice(ann, agentserver.ModelChoice{Model: "opus"})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeConflict, codeOfErr(t, err))

	err = agentserver.CheckModelChoice(ann, agentserver.ModelChoice{Effort: "max"})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))

	// 老代理没上报清单：提示更新（同样是 409 conflict）。
	err = agentserver.CheckModelChoice(agentserver.AnnouncedWhitelist{}, agentserver.ModelChoice{Model: "sonnet"})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	msg := err.Error()
	assert.Contains(t, msg, "更新")
}

func TestModelChoiceError(t *testing.T) {
	cases := []struct {
		code       string
		wantStatus int
		wantCode   string
	}{
		{agentserver.AgentRejectModelNotAllowed, 409, model.CodeConflict},
		{"unknown_frame", 409, model.CodeConflict},
		{agentserver.AgentRejectPairingRequired, 403, model.CodeForbidden},
		{agentserver.AgentRejectInvalidSignature, 403, model.CodeForbidden},
		{agentserver.AgentRejectAgentPaused, 409, model.CodeConflict},
		{agentserver.AgentRejectModeOff, 409, model.CodeConflict},
		{agentserver.AgentRejectRateLimited, 429, model.CodeRateLimited},
		{agentserver.AgentRejectSessionLimit, 409, model.CodeConflict},
		{agentserver.AgentRejectSpawnFailed, 500, model.CodeInternal},
		{"agent_offline", 409, model.CodeAgentOffline},
		{"some_unknown_code", 500, model.CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			err := agentserver.ModelChoiceError(tc.code)
			require.Error(t, err)
			assert.Equal(t, tc.wantStatus, statusOfErr(t, err))
			assert.Equal(t, tc.wantCode, codeOfErr(t, err))
		})
	}
	// unknown_frame 的白话提示必须是“请先更新”，不是 internal。
	assert.Contains(t, agentserver.ModelChoiceError("unknown_frame").Error(), "更新")
}

// TestInterjectRejectError 票 67：插话应答路径与切换模型共用同一张映射，
// 动作文案换成“插话”；unknown_frame 提示更新、签名门禁 403。
func TestInterjectRejectError(t *testing.T) {
	cases := []struct {
		code       string
		wantStatus int
		wantCode   string
	}{
		{"unknown_frame", 409, model.CodeConflict},
		{agentserver.AgentRejectPairingRequired, 403, model.CodeForbidden},
		{agentserver.AgentRejectInvalidSignature, 403, model.CodeForbidden},
		{agentserver.AgentRejectAgentPaused, 409, model.CodeConflict},
		{agentserver.AgentRejectModeOff, 409, model.CodeConflict},
		{agentserver.AgentRejectRateLimited, 429, model.CodeRateLimited},
		{"agent_offline", 409, model.CodeAgentOffline},
		{"some_unknown_code", 500, model.CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.code, subfunc(t, tc.code, tc.wantStatus, tc.wantCode))
	}
	assert.Contains(t, agentserver.InterjectRejectError("unknown_frame").Error(), "再插话")
	assert.Contains(t, agentserver.InterjectRejectError(agentserver.AgentRejectAgentPaused).Error(), "暂停，暂时不能插话")
	assert.Contains(t, agentserver.InterjectRejectError(agentserver.AgentRejectModeOff).Error(), "暂时不能插话")
}

// subfunc 是 TestInterjectRejectError 的单例子断言（表驱动用）。
func subfunc(t *testing.T, code string, wantStatus int, wantCode string) func(*testing.T) {
	return func(t *testing.T) {
		err := agentserver.InterjectRejectError(code)
		require.Error(t, err)
		assert.Equal(t, wantStatus, statusOfErr(t, err))
		assert.Equal(t, wantCode, codeOfErr(t, err))
	}
}

// TestFrameModelFieldsCompatibility 帧词汇只增不改的线上兼容：不带新字段的
// 帧序列化字节不含新键（老代理/老服务端的形态）；新字段解码进 Frame；老
// 帧解码到新结构时新字段保持零值。
func TestFrameModelFieldsCompatibility(t *testing.T) {
	old := agentserver.Frame{
		Type: agentserver.FrameSessionStart, SessionRowID: "row-1",
		ClaudeSessionID: "sid-1", Cwd: "C:/w", Text: "hi",
	}
	raw, err := json.Marshal(old)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "model", "空取值不得出现新键")
	assert.NotContains(t, string(raw), "effort")

	withChoice := old
	withChoice.Model = "sonnet"
	withChoice.Effort = "high"
	raw, err = json.Marshal(withChoice)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"model":"sonnet"`)
	assert.Contains(t, string(raw), `"effort":"high"`)

	// 未知字段（新服务端发给老代理形态的帧）解码到 Frame：新字段照常取值。
	var decoded agentserver.Frame
	require.NoError(t, json.Unmarshal([]byte(
		`{"type":"whitelist.announce","seq":1,"models":[{"id":"sonnet","label":"S"}],"efforts":["low"],"default_model":"sonnet","default_effort":"low"}`), &decoded))
	require.Len(t, decoded.Models, 1)
	assert.Equal(t, "sonnet", decoded.Models[0].ID)
	assert.Equal(t, []string{"low"}, decoded.Efforts)
	assert.Equal(t, "sonnet", decoded.DefaultModel)
	assert.Equal(t, "low", decoded.DefaultEffort)

	// 老帧（没有新字段）解码：零值。
	var legacy agentserver.Frame
	require.NoError(t, json.Unmarshal([]byte(
		`{"type":"session.start","session_row_id":"row-1","cwd":"C:/w","text":"hi"}`), &legacy))
	assert.Empty(t, legacy.Model)
	assert.Empty(t, legacy.Effort)
	assert.Empty(t, legacy.Models)
}
