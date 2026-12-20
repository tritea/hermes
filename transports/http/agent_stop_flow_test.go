// 代理通道 session.stop 的黑盒用例（票 60，spec 决策 67）：REST 结束 → WS
// 下发 stop 帧（行 ID + claude 会话键 + 服务器 seq）；校验链与打断端点同
// 口径（别人的/不存在的会话 404、hook 会话与离线代理 409 agent_offline）；
// 与打断同一待遇的止损通道——默认全拦的邮箱二次验证门放行、不限流。
// stop → 进程退出 → exited 上报的代理侧全链路在 agent 包的 BDD 用例
// （session_stop_residual_test.go 与既有 session_interrupt_test.go）钉住。
package http_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// REST 结束 → WS 收 session.stop；重复调用同样 204（重复 stop 无害：代理
// 侧行已在就再收一轮退出，行不在就按已结束上报，见票 60 的代理侧改动）。
func TestAgentSessionStop_ForwardsFrame(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, tokenID, userID := newAgentUser(t, k, "stop@example.com")
	rowID := "row-stop"
	seedAgentTokenSession(t, k, userID, rowID, "claude-sess-stop", tokenID)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)

	status, env := k.DoJSON(http.MethodPost, "/api/v1/sessions/"+rowID+"/stop", access, nil)
	require.Equal(t, http.StatusNoContent, status)
	require.Nil(t, env.Error)

	f, err := readCommandFrame(t, ws)
	require.NoError(t, err)
	assert.Equal(t, "session.stop", f.Type)
	assert.Equal(t, "claude-sess-stop", f.ClaudeSessionID, "代理按 claude 会话键定位本地进程")
	assert.Equal(t, rowID, f.SessionRowID, "上传帧按行 ID 回挂")
	assert.Greater(t, f.Seq, int64(0), "服务器出站帧带连接内 seq（代理入站幂等的依据）")

	// 幂等：重复点击同样 204。
	status, env = k.DoJSON(http.MethodPost, "/api/v1/sessions/"+rowID+"/stop", access, nil)
	require.Equal(t, http.StatusNoContent, status)
	require.Nil(t, env.Error)
}

// 拒绝矩阵与打断端点同口径：别人的会话 404、不存在的会话 404、hook 会话
// 409 agent_offline、离线代理 409 agent_offline。
func TestAgentSessionStop_RejectMatrix(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, tokenID, userID := newAgentUser(t, k, "stop-reject@example.com")
	seedAgentTokenSession(t, k, userID, "row-stop-ok", "it-sess", tokenID)

	otherAccess := k.NewUser("stop-reject-other@example.com", "pw-12345678")
	hooksToken := k.CreateAPIToken("本机 hook")
	seedAgentTokenSession(t, k, userID, "row-stop-hooks", "it-hooks-sess", agentTokenRowID(t, k, hooksToken[len("hermes_"):][:12]))
	seedAgentTokenSession(t, k, userID, "row-stop-offline", "it-off-sess", "ghost-token-id")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)

	// 别人的会话 404（在线的代理也不能结束别人的会话）。
	status, env := k.DoJSON(http.MethodPost, "/api/v1/sessions/row-stop-ok/stop", otherAccess, nil)
	require.Equal(t, http.StatusNotFound, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "not_found", env.Error.Code)

	// 不存在的会话 404。
	status, env = k.DoJSON(http.MethodPost, "/api/v1/sessions/row-stop-missing/stop", access, nil)
	require.Equal(t, http.StatusNotFound, status)

	// hook 会话 409 agent_offline。
	status, env = k.DoJSON(http.MethodPost, "/api/v1/sessions/row-stop-hooks/stop", access, nil)
	require.Equal(t, http.StatusConflict, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "agent_offline", env.Error.Code)

	// 代理离线（Token 无连接）409 agent_offline。
	status, env = k.DoJSON(http.MethodPost, "/api/v1/sessions/row-stop-offline/stop", access, nil)
	require.Equal(t, http.StatusConflict, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "agent_offline", env.Error.Code)
}

// 止损通道（票 60，spec 决策 67）：默认全拦的邮箱二次验证门放行“结束”
// ——未验证也不得回 403 step_up_required（与 interrupt 的对照断言同口径，
// 见 session_views_stepup_test.go）。未配对的设备同样能结束。
func TestAgentSessionStop_StepUpGateLetsThrough(t *testing.T) {
	k := stepUpKit(t)
	k.NewUser("stop-stepup@example.com", "password-123")
	uid := getUserIDByEmail(t, k, "stop-stepup@example.com")
	seedAgentSession(t, k, uid, "row-stop-gate", "sid-stop-gate")

	status, env := k.DoJSON(http.MethodPost, "/api/v1/sessions/row-stop-gate/stop", k.Token, nil)
	assert.NotEqual(t, http.StatusForbidden, status, "结束是止损通道，免验证")
	if env.Error != nil {
		assert.NotEqual(t, model.CodeStepUpRequired, env.Error.Code)
	}
}
