// 模型/推理强度 HTTP 入口的黑盒用例（票 58）：代理面板带清单、切换同步等
// 应答并刷新详情、清单外 409、发消息的取值一致性与帧字段、新建会话带取值。
// 复用 agent_ws_helpers_test.go 的假代理 WS 手法。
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

// modelAnnounce 构造带清单的 announce 帧（票 58）。
func modelAnnounce(seq int64) agentFrame {
	return agentFrame{
		Type:          "whitelist.announce",
		Seq:           seq,
		Folders:       []string{remoteFolder},
		ClaudeVersion: "2.1.91",
		Models: []agentOfferedModel{
			{ID: "default", Label: "默认（当前：claude-sonnet-4-6）"},
			{ID: "sonnet", Label: "claude-sonnet-4-6"},
			{ID: "opus", Label: "claude-opus-4-5"},
		},
		Efforts:       []string{"low", "medium", "high", "max"},
		DefaultModel:  "sonnet",
		DefaultEffort: "high",
	}
}

// TestSessionModel_StepUpGate 未通过邮箱安全验证：切换端点 403
// step_up_required（与发消息同一道门）。
func TestSessionModel_StepUpGate(t *testing.T) {
	k := stepUpKit(t)
	k.NewUser("model-stepup@example.com", "pw-12345678")
	uid := getUserIDByEmail(t, k, "model-stepup@example.com")
	seedAgentSession(t, k, uid, "row-stepup", "sid-stepup")

	status, env := k.DoJSON(http.MethodPost, "/api/v1/sessions/row-stepup/model", k.Token,
		map[string]any{"model": "sonnet"})
	require.Equal(t, http.StatusForbidden, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeStepUpRequired, env.Error.Code)
}

// TestSessionModel_HTTPFlow 切换 200 → 行与详情新值；清单外 409；取值一致
// 的 message.send 帧带行值、不一致 409；新建会话的取值进 session.start。
func TestSessionModel_HTTPFlow(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, userID := newAgentUser(t, k, "model-flow@example.com")
	seedAgentTokenSession(t, k, userID, "row-model", "sid-model", tokenID)
	require.NoError(t, k.DB.Model(&model.ClaudeSession{}).Where("id = ?", "row-model").
		Updates(map[string]any{
			"state": model.ClaudeSessionStateIdle, "model": "sonnet", "effort": "low",
		}).Error)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, modelAnnounce(1))
	waitAnnounced(t, k, tokenID)

	// GET /agent/proxies 带清单、档位与缺省值。
	st, env := k.DoJSON(http.MethodGet, "/api/v1/agent/proxies", access, nil)
	require.Equal(t, http.StatusOK, st)
	var proxies []struct {
		AgentID       string              `json:"agent_id"`
		Models        []agentOfferedModel `json:"models"`
		Efforts       []string            `json:"efforts"`
		DefaultModel  string              `json:"default_model"`
		DefaultEffort string              `json:"default_effort"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &proxies))
	require.Len(t, proxies, 1)
	assert.Equal(t, publicID, proxies[0].AgentID)
	assert.Len(t, proxies[0].Models, 3)
	assert.Equal(t, []string{"low", "medium", "high", "max"}, proxies[0].Efforts)
	assert.Equal(t, "sonnet", proxies[0].DefaultModel)
	assert.Equal(t, "high", proxies[0].DefaultEffort)

	// 切换：POST 挂起，假代理收到 session.set_model 后回 model_result。
	switched := make(chan rawResult, 1)
	go func() {
		switched <- doRawJSON(k, http.MethodPost, "/api/v1/sessions/row-model/model", access,
			map[string]any{"model": "opus", "effort": "high"})
	}()
	f, err := readCommandFrame(t, ws)
	require.NoError(t, err)
	require.Equal(t, "session.set_model", f.Type)
	assert.Equal(t, "row-model", f.SessionRowID)
	assert.Equal(t, "opus", f.Model)
	assert.Equal(t, "high", f.Effort)
	assert.NotEmpty(t, f.RequestID)
	writeAgentFrame(t, ws, agentFrame{
		Type: "session.model_result", Seq: 2,
		RequestID: f.RequestID, SessionRowID: "row-model", Model: "opus", Effort: "high",
	})
	res := <-switched
	require.NoError(t, res.err)
	require.Equal(t, http.StatusOK, res.status, "切换成功应 200：%s", string(res.body))
	var detail struct {
		Model  string `json:"model"`
		Effort string `json:"effort"`
	}
	require.NoError(t, json.Unmarshal(decodeEnvelope(t, res).Data, &detail))
	assert.Equal(t, "opus", detail.Model, "回应即刷新后的详情")
	assert.Equal(t, "high", detail.Effort)

	// 清单外的取值：409 conflict，不下发帧（不读 WS——读到超时反而慢）。
	st, env = k.DoJSON(http.MethodPost, "/api/v1/sessions/row-model/model", access,
		map[string]any{"model": "haiku"})
	assert.Equal(t, http.StatusConflict, st)
	assert.Equal(t, model.CodeConflict, env.Error.Code, "错误包络：%s", string(env.Data))

	// 发消息：请求体取值与行不一致 → 409（切换后旧签名注定失败）。
	st, env = k.DoJSON(http.MethodPost, "/api/v1/sessions/row-model/messages", access,
		map[string]any{"text": "hi", "model": "sonnet"})
	assert.Equal(t, http.StatusConflict, st)
	assert.Equal(t, model.CodeConflict, env.Error.Code)

	// 一致 → 204，帧带行上的取值。
	sent := make(chan rawResult, 1)
	go func() {
		sent <- doRawJSON(k, http.MethodPost, "/api/v1/sessions/row-model/messages", access,
			map[string]any{"text": "hi", "model": "opus", "effort": "high"})
	}()
	f, err = readAgentFrame(t, ws)
	require.NoError(t, err)
	require.Equal(t, "message.send", f.Type)
	assert.Equal(t, "opus", f.Model)
	assert.Equal(t, "high", f.Effort)
	res = <-sent
	require.NoError(t, res.err)
	assert.Equal(t, http.StatusNoContent, res.status)

	// 新建会话带取值：session.start 帧带 model/effort，行也落值。
	created := make(chan rawResult, 1)
	go func() {
		created <- doRawJSON(k, http.MethodPost, "/api/v1/agent/sessions", access,
			map[string]any{"agent_id": publicID, "folder": remoteFolder, "text": "第一条", "model": "sonnet", "effort": "high"})
	}()
	f, err = readAgentFrame(t, ws)
	require.NoError(t, err)
	require.Equal(t, "session.start", f.Type)
	assert.Equal(t, "sonnet", f.Model)
	assert.Equal(t, "high", f.Effort)
	res = <-created
	require.NoError(t, res.err)
	require.Equal(t, http.StatusOK, res.status, "%s", string(res.body))

	// GET /sessions/{id} 与 GET /sessions 的条目暴露 effort。
	st, env = k.DoJSON(http.MethodGet, "/api/v1/sessions/row-model", access, nil)
	require.Equal(t, http.StatusOK, st)
	require.NoError(t, json.Unmarshal(env.Data, &detail))
	assert.Equal(t, "high", detail.Effort)

	st, env = k.DoJSON(http.MethodGet, "/api/v1/sessions?limit=50", access, nil)
	require.Equal(t, http.StatusOK, st)
	var page struct {
		Items []struct {
			ID     string `json:"id"`
			Model  string `json:"model"`
			Effort string `json:"effort"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &page))
	var found bool
	for _, item := range page.Items {
		if item.ID == "row-model" {
			found = true
			assert.Equal(t, "opus", item.Model)
			assert.Equal(t, "high", item.Effort)
		}
	}
	assert.True(t, found, "列表应包含该会话")
	time.Sleep(10 * time.Millisecond)
}
