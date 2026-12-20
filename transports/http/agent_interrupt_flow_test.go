// 代理通道 session.interrupt 的黑盒用例（票 21，spec 决策 33）：REST 打断
// → WS 下发 interrupt 帧（行 ID + claude 会话键 + 服务器 seq）；校验链与
// 发送端点同口径（别人的/不存在的会话 404、hook 会话与离线代理 409
// agent_offline）；幂等——重复点击同样 204（代理侧对空闲进程 Interrupt
// 无害）。interrupt→claude 停止→idle 收敛→进程保留的全链路在 agent 包的
// BDD 用例（session_interrupt_test.go）里对着假 claude 钉住。
package http_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
)

// REST 打断 → WS 收 session.interrupt；重复调用同样 204（幂等）。
func TestAgentSessionInterrupt_ForwardsFrame(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, tokenID, userID := newAgentUser(t, k, "interrupt@example.com")
	rowID := "row-interrupt"
	seedAgentTokenSession(t, k, userID, rowID, "claude-sess-it", tokenID)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)

	status, env := k.DoJSON(http.MethodPost, "/api/v1/sessions/"+rowID+"/interrupt", access, nil)
	require.Equal(t, http.StatusNoContent, status)
	require.Nil(t, env.Error)

	f, err := readCommandFrame(t, ws)
	require.NoError(t, err)
	assert.Equal(t, "session.interrupt", f.Type)
	assert.Equal(t, "claude-sess-it", f.ClaudeSessionID, "代理按 claude 会话键定位本地进程")
	assert.Equal(t, rowID, f.SessionRowID, "上传帧按行 ID 回挂")
	assert.Greater(t, f.Seq, int64(0), "服务器出站帧带连接内 seq（代理入站幂等的依据）")

	// 幂等：重复点击同样 204，代理侧空闲进程 Interrupt 无害。
	status, env = k.DoJSON(http.MethodPost, "/api/v1/sessions/"+rowID+"/interrupt", access, nil)
	require.Equal(t, http.StatusNoContent, status)
	require.Nil(t, env.Error)
}

// 拒绝矩阵与发送端点同口径：别人的会话 404、不存在的会话 404、hook 会话
// 409 agent_offline、离线代理 409 agent_offline。
func TestAgentSessionInterrupt_RejectMatrix(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, tokenID, userID := newAgentUser(t, k, "interrupt-reject@example.com")
	seedAgentTokenSession(t, k, userID, "row-it-ok", "it-sess", tokenID)

	otherAccess := k.NewUser("interrupt-reject-other@example.com", "pw-12345678")
	hooksToken := k.CreateAPIToken("本机 hook")
	seedAgentTokenSession(t, k, userID, "row-it-hooks", "it-hooks-sess", agentTokenRowID(t, k, hooksToken[len("hermes_"):][:12]))
	seedAgentTokenSession(t, k, userID, "row-it-offline", "it-off-sess", "ghost-token-id")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)

	// 别人的会话 404（在线的代理也不能打断别人的会话）。
	status, env := k.DoJSON(http.MethodPost, "/api/v1/sessions/row-it-ok/interrupt", otherAccess, nil)
	require.Equal(t, http.StatusNotFound, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "not_found", env.Error.Code)

	// 不存在的会话 404。
	status, env = k.DoJSON(http.MethodPost, "/api/v1/sessions/row-missing/interrupt", access, nil)
	require.Equal(t, http.StatusNotFound, status)

	// hook 会话 409 agent_offline。
	status, env = k.DoJSON(http.MethodPost, "/api/v1/sessions/row-it-hooks/interrupt", access, nil)
	require.Equal(t, http.StatusConflict, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "agent_offline", env.Error.Code)

	// 代理离线（Token 无连接）409 agent_offline。
	status, env = k.DoJSON(http.MethodPost, "/api/v1/sessions/row-it-offline/interrupt", access, nil)
	require.Equal(t, http.StatusConflict, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "agent_offline", env.Error.Code)
}
