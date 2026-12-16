// 默认全拦的邮箱二次验证门（票 46，spec 决策 52 修订版）：登录会话未通过
// 验证前，所有需要登录的接口（含全部“读”）一律 403 step_up_required；
// 账号锁定时 429 step_up_locked。只有认证域自身（/auth/*、/auth/step-up/*）、
// /setup/*、健康检查、代理 WS 端点与 hook 上报不在这道门内。前端零改动：
// 仍靠现有全局拦截器处理 403/429。
package http_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// gatedReadPaths 是默认全拦下未验证时应全部 403 的代表性接口（会话各读、
// 代理面板/索引、收件箱、请求列表、指令、接入码、设置、长轮询）。请求组整体
// 在内，唯独决策动作走处理器判定：allow 仍要验证、deny 是破窗（见下方断言）。
func gatedReadPaths(rowID string) []string {
	return []string{
		"/api/v1/sessions",
		"/api/v1/sessions/" + rowID,
		"/api/v1/sessions/" + rowID + "/messages",
		"/api/v1/sessions/" + rowID + "/events",
		"/api/v1/agent/proxies",
		"/api/v1/agent/folders?agent_id=x",
		"/api/v1/agent/resumable?agent_id=x&folder=C:/work/demo",
		"/api/v1/agent/dirs?agent_id=x&folder=C:/work/demo",
		"/api/v1/notices",
		"/api/v1/requests",
		"/api/v1/sessions/" + rowID + "/instructions",
		"/api/v1/tokens",
		"/api/v1/settings",
		"/api/v1/events?wait=0",
	}
}

// TestStepUpGate_DefaultDenyBeforeVerification ①②：未验证时上面的接口全部
// 403 step_up_required；认证域自身的端点不受影响（状态、发码、登录、续期、
// 登出）。
func TestStepUpGate_DefaultDenyBeforeVerification(t *testing.T) {
	k := stepUpKit(t)
	k.NewUser("stepup-gate@example.com", "password-123")
	uid := getUserIDByEmail(t, k, "stepup-gate@example.com")
	seedAgentSession(t, k, uid, "row-gate", "sid-gate")

	for _, path := range gatedReadPaths("row-gate") {
		status, env := k.DoJSON(http.MethodGet, path, k.Token, nil)
		require.Equal(t, http.StatusForbidden, status, "%s 未验证时应 403", path)
		require.NotNil(t, env.Error, "%s", path)
		assert.Equal(t, model.CodeStepUpRequired, env.Error.Code, "%s", path)
	}

	// 止损（免验证）：打断与“拒绝权限”都不是读——不得回 403 step_up。
	status, env := k.DoJSON(http.MethodPost, "/api/v1/sessions/row-gate/interrupt", k.Token, nil)
	assert.NotEqual(t, http.StatusForbidden, status, "interrupt 是止损通道，免验证")
	if env.Error != nil {
		assert.NotEqual(t, model.CodeStepUpRequired, env.Error.Code)
	}
	status, env = k.PostJSON("/api/v1/requests/any/decision", map[string]any{"type": "deny"})
	assert.NotEqual(t, http.StatusForbidden, status, "拒绝权限是破窗通道，免验证")
	if env.Error != nil {
		assert.NotEqual(t, model.CodeStepUpRequired, env.Error.Code)
	}

	// ② 认证域自身不受影响：状态、发码照常。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/auth/step-up/status", k.Token, nil)
	require.Equal(t, http.StatusOK, status, "验证状态接口必须可用: %+v", env.Error)
	status, env = k.PostJSON("/api/v1/auth/step-up/request", nil)
	require.Equal(t, http.StatusAccepted, status, "发码接口必须可用: %+v", env.Error)

	// 登录不受门影响：错误口令是 401（认证失败），而不是 403 step_up。
	status, env = k.PostJSON("/api/v1/auth/login", map[string]string{
		"email": "stepup-gate@example.com", "password": "wrong-password",
	})
	require.Equal(t, http.StatusUnauthorized, status, "登录接口不受二次验证门影响")
	if env.Error != nil {
		assert.NotEqual(t, model.CodeStepUpRequired, env.Error.Code)
	}

	// 续期与登出照常：登录拿一对新凭证 → refresh → logout。
	loginStatus, loginEnv := k.Login("stepup-gate@example.com", "password-123")
	require.Equal(t, http.StatusOK, loginStatus, "登录接口必须可用: %+v", loginEnv.Error)
	access, refresh := testkit.TokenPair(t, loginEnv)
	status, env = k.DoJSON(http.MethodPost, "/api/v1/auth/refresh", "", map[string]string{"refresh_token": refresh})
	require.Equal(t, http.StatusOK, status, "续期接口必须可用: %+v", env.Error)
	status, env = k.DoJSON(http.MethodPost, "/api/v1/auth/logout", access, nil)
	assert.NotEqual(t, http.StatusForbidden, status, "登出接口不受二次验证门影响: %+v", env.Error)
}

// TestStepUpGate_UnlockedAllowsReads ③：验证通过后同一批接口恢复。
func TestStepUpGate_UnlockedAllowsReads(t *testing.T) {
	k := stepUpKit(t)
	k.NewUser("stepup-gate-open@example.com", "password-123")
	uid := getUserIDByEmail(t, k, "stepup-gate-open@example.com")
	seedAgentSession(t, k, uid, "row-open", "sid-open")

	code := sendStepUpCode(t, k)
	status, env := k.PostJSON("/api/v1/auth/step-up/verify", map[string]string{"code": code})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)

	for _, path := range []string{
		"/api/v1/sessions",
		"/api/v1/sessions/row-open",
		"/api/v1/sessions/row-open/messages",
		"/api/v1/sessions/row-open/events",
		"/api/v1/tokens",
		"/api/v1/notices",
		"/api/v1/events?wait=0",
	} {
		status, env := k.DoJSON(http.MethodGet, path, k.Token, nil)
		require.Equal(t, http.StatusOK, status, "解锁后 %s 应正常返回: %+v", path, env.Error)
	}
}

// TestStepUpGate_LockedBlocksEverything ④：账号锁定时代表性接口 429
// step_up_locked（与写接口同语义）。
func TestStepUpGate_LockedBlocksEverything(t *testing.T) {
	k := stepUpKit(t)
	k.NewUser("stepup-gate-lock@example.com", "password-123")
	uid := getUserIDByEmail(t, k, "stepup-gate-lock@example.com")
	seedAgentSession(t, k, uid, "row-gate-lock", "sid-gate-lock")

	code := sendStepUpCode(t, k)
	bad := wrongStepUpCode(code)
	for i := 0; i < 5; i++ {
		k.PostJSON("/api/v1/auth/step-up/verify", map[string]string{"code": bad})
	}
	for _, path := range []string{
		"/api/v1/sessions",
		"/api/v1/sessions/row-gate-lock",
		"/api/v1/tokens",
		"/api/v1/events?wait=0",
	} {
		status, env := k.DoJSON(http.MethodGet, path, k.Token, nil)
		require.Equal(t, http.StatusTooManyRequests, status, "%s 锁定时应 429", path)
		require.NotNil(t, env.Error, "%s", path)
		assert.Equal(t, model.CodeStepUpLocked, env.Error.Code, "%s", path)
	}
}
