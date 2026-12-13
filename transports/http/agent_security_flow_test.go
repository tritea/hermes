// 票 23 C0 层的黑盒用例：指令帧带来源 IP（审计来源）、停止全部远程会话、
// 每用户限流（超限 429 rate_limited）。复用假代理 WS 手法与真实路由。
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

// 指令帧带来源 IP（票 23）：web 调 POST /agent/sessions 下发的 session.start
// 帧带 client_ip（contextx.IP 透传），代理审计按它记录“谁发起”。
func TestAgentFrames_CarryClientIP(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, _ := newAgentUser(t, k, "client-ip@example.com")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	st, env := k.DoJSON(http.MethodPost, "/api/v1/agent/sessions", access, map[string]any{
		"agent_id": publicID,
		"folder":   remoteFolder,
		"text":     "第一条消息",
	})
	require.Equal(t, http.StatusOK, st, "建会话应成功：%s", env)

	require.Eventually(t, func() bool {
		f, err := readAgentFrame(t, ws)
		if err != nil {
			return false
		}
		return f.Type == "session.start" && f.ClientIP != ""
	}, 3*time.Second, 10*time.Millisecond, "session.start 帧应带来源 IP")
}

// 停止全部远程会话（票 23）：属主名下 active（running/waiting/idle）且
// source=agent 的会话逐一下发 session.stop（代理在线的才计数）；ended 与
// 非代理会话不动；回应 {stopped: N}。
func TestAgentStopAll_StopsOwnedAgentSessions(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, tokenID, userID := newAgentUser(t, k, "stop-all@example.com")

	// 三条代理会话：running / idle（都停）与 ended（不停）。
	seedAgentTokenSession(t, k, userID, "row-sa1", "sid-sa1", tokenID)
	seedAgentTokenSession(t, k, userID, "row-sa2", "sid-sa2", tokenID)
	require.NoError(t, k.DB.Model(&model.ClaudeSession{}).Where("id = ?", "row-sa2").
		Update("state", model.ClaudeSessionStateIdle).Error)
	seedAgentTokenSession(t, k, userID, "row-sa3", "sid-sa3", tokenID)
	require.NoError(t, k.DB.Model(&model.ClaudeSession{}).Where("id = ?", "row-sa3").
		Updates(map[string]any{"state": model.ClaudeSessionStateEnded, "ended_at": time.Now().UTC()}).Error)
	// 一条 hooks 会话（随机 token 行）：不属代理通道，停止全部不碰。
	seedAgentTokenSession(t, k, userID, "row-hook", "sid-hook", "hooks-token-row")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	st, env := k.DoJSON(http.MethodPost, "/api/v1/agent/sessions/stop-all", access, nil)
	require.Equal(t, http.StatusOK, st, "停止全部应成功：%s", env)
	var data struct {
		Stopped int `json:"stopped"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &data), "回应必须是 {stopped: N}：%s", string(env.Data))
	assert.Equal(t, 2, data.Stopped, "只数代理在线的活跃代理会话")

	// 代理侧收到两条 session.stop（行 ID 对得上）。
	stops := map[string]bool{}
	require.Eventually(t, func() bool {
		for {
			f, err := readAgentFrame(t, ws)
			if err != nil {
				break
			}
			if f.Type == "session.stop" {
				stops[f.SessionRowID] = true
			}
		}
		return stops["row-sa1"] && stops["row-sa2"]
	}, 3*time.Second, 10*time.Millisecond, "活跃代理会话应收到 session.stop")
	assert.NotContains(t, stops, "row-sa3", "ended 会话不重发停止")
	assert.NotContains(t, stops, "row-hook", "hooks 会话不经代理通道停止")
}

// 每用户限流（票 23）：低配置 Kit 上第三笔请求回 429 rate_limited；别的
// 用户不受影响。
func TestAgentRateLimit_PerUser429(t *testing.T) {
	cfg := testkit.NewTestConfig(t)
	cfg.Agent.RateLimitPerMinute = 2
	cfg.Agent.RateLimitBurst = 2
	k := testkit.New(t, testkit.Options{Cfg: cfg})
	access, _, _, _, _ := newAgentUser(t, k, "ratelimit-a@example.com")
	accessB, _, _, _, _ := newAgentUser(t, k, "ratelimit-b@example.com")

	path := "/api/v1/agent/sessions"
	body := map[string]any{"agent_id": "nobody", "folder": remoteFolder, "text": "x"}
	st1, _ := k.DoJSON(http.MethodPost, path, access, body)
	st2, _ := k.DoJSON(http.MethodPost, path, access, body)
	require.NotEqual(t, http.StatusTooManyRequests, st1)
	require.NotEqual(t, http.StatusTooManyRequests, st2)
	st3, env3 := k.DoJSON(http.MethodPost, path, access, body)
	require.Equal(t, http.StatusTooManyRequests, st3, "第三笔应 429")
	require.Contains(t, string(env3.Error.Code), "rate_limited")

	stB, _ := k.DoJSON(http.MethodPost, path, accessB, body)
	require.NotEqual(t, http.StatusTooManyRequests, stB, "另一用户的桶独立")
}
