// 高危操作邮箱二次验证（票 26）的黑盒用例：真实路由、真实装配、临时库、
// 假时钟与记录型邮件渠道。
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
	"git.podcode.net/podcode/hermes/pkg/mail"
)

// stepUpKit 返回启用二次验证守卫的测试宿主。
func stepUpKit(t *testing.T) *testkit.Kit {
	t.Helper()
	cfg := testkit.NewTestConfig(t)
	cfg.Auth.StepUp.Enabled = true
	return testkit.New(t, testkit.Options{Cfg: cfg})
}

// stepUpStatusOf 拉当前登录的二次验证状态。
func stepUpStatusOf(t *testing.T, k *testkit.Kit) map[string]any {
	t.Helper()
	status, env := k.DoJSON(http.MethodGet, "/api/v1/auth/step-up/status", k.Token, nil)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	var data map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &data))
	return data
}

// sendStepUpCode 请求验证码并返回邮件里的 6 位数字。
func sendStepUpCode(t *testing.T, k *testkit.Kit) string {
	t.Helper()
	status, env := k.PostJSON("/api/v1/auth/step-up/request", nil)
	require.Equal(t, http.StatusAccepted, status, "%+v", env.Error)
	code := k.Mail.LastCode()
	require.Len(t, code, 6)
	return code
}

// wrongStepUpCode 返回一个一定与真实验证码不同的 6 位码。
func wrongStepUpCode(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

// TestStepUpFlow_UnlockRelockAndGuardedEndpoints 覆盖主线（票 46 起默认
// 全拦，但止损与拒绝权限仍免验证）：未解锁时高危端点与会话/登录会话列表
// 被拦，状态接口放行；验证通过后放行；主动上锁后立即重新拦截。
func TestStepUpFlow_UnlockRelockAndGuardedEndpoints(t *testing.T) {
	k := stepUpKit(t)
	k.NewUser("stepup-main@example.com", "password-123")

	// 票 46（spec 决策 52 修订）：默认全拦——登录会话列表（session_routes
	// 组，不属于 auth.go 的公开路由）也要验证；只有 step-up 状态接口放行。
	// 止损（interrupt）与权限决策的免验证见后续断言。
	status, env := k.DoJSON(http.MethodGet, "/api/v1/auth/sessions", k.Token, nil)
	require.Equal(t, http.StatusForbidden, status, "未验证时登录会话列表也应被拦")
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeStepUpRequired, env.Error.Code)
	status, env = k.DoJSON(http.MethodGet, "/api/v1/auth/step-up/status", k.Token, nil)
	require.Equal(t, http.StatusOK, status, "验证状态接口必须可用")
	// 止损通道：未验证时打断也不被这道门拦（代理离线按既有错误返回，
	// 但绝不能是 step_up_required）。
	status, env = k.DoJSON(http.MethodPost, "/api/v1/sessions/any-session/interrupt", k.Token, nil)
	assert.NotEqual(t, http.StatusForbidden, status, "interrupt 是止损通道，免验证")
	if env.Error != nil {
		assert.NotEqual(t, model.CodeStepUpRequired, env.Error.Code)
	}
	st := stepUpStatusOf(t, k)
	assert.Equal(t, true, st["required"])
	assert.Equal(t, false, st["unlocked"])

	// 高危端点：创建接入码返回 403 step_up_required。
	status, env = k.PostJSON("/api/v1/tokens", map[string]string{"name": "blocked"})
	require.Equal(t, http.StatusForbidden, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeStepUpRequired, env.Error.Code)

	// 获取验证码并通过，才能创建一条本机 hook 接入码来挂起请求。
	code := sendStepUpCode(t, k)
	status, env = k.PostJSON("/api/v1/auth/step-up/verify", map[string]string{"code": code})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	st = stepUpStatusOf(t, k)
	assert.Equal(t, true, st["unlocked"])
	hookToken := k.CreateAPIToken("stepup-main machine")

	// 主动上锁后：拒绝权限永远免拦截（止损/破窗），允许权限被拦。
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/auth/step-up/lock", k.Token, nil)
	require.Equal(t, http.StatusNoContent, status)
	held := startHold(k, hookToken, bashHookBodyFor("stepup-sess-1", "rm -rf /tmp/x"))
	uid := getUserIDByEmail(t, k, "stepup-main@example.com")
	req := requestRowOf(t, k, uid)
	status, env = decideJSON(k, req.ID, map[string]any{"type": "allow"})
	require.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, model.CodeStepUpRequired, env.Error.Code)
	status, env = decideJSON(k, req.ID, map[string]any{"type": "deny"})
	require.Equal(t, http.StatusOK, status, "拒绝权限必须放行: %+v", env.Error)
	<-held

	// 冷却期过后重新验证：解锁后高危端点放行。
	k.Clock.Advance(61 * time.Second)
	code = sendStepUpCode(t, k)
	status, env = k.PostJSON("/api/v1/auth/step-up/verify", map[string]string{"code": code})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	status, env = k.PostJSON("/api/v1/tokens", map[string]string{"name": "unlocked"})
	require.Equal(t, http.StatusCreated, status, "%+v", env.Error)

	// 主动上锁：下一次高危操作立刻重新要求验证。
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/auth/step-up/lock", k.Token, nil)
	require.Equal(t, http.StatusNoContent, status)
	status, env = k.PostJSON("/api/v1/tokens", map[string]string{"name": "relocked"})
	require.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, model.CodeStepUpRequired, env.Error.Code)
}

// TestStepUpFlow_RememberDays78 覆盖线上键名（票 78）：verify 带
// remember_days: 7 → /status 的 expires_at 距今约 7 天，通过守卫的高危
// 操作不缩水；不带键的现状路径维持 30 分钟窗口。
func TestStepUpFlow_RememberDays78(t *testing.T) {
	k := stepUpKit(t)
	k.NewUser("stepup-remember@example.com", "password-123")

	// 勾 7 天：expires_at 距今约 7 天（容差吃秒级执行误差）。
	code := sendStepUpCode(t, k)
	status, env := k.PostJSON("/api/v1/auth/step-up/verify", map[string]any{"code": code, "remember_days": 7})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	st := stepUpStatusOf(t, k)
	expiresAt, err := time.Parse(time.RFC3339, st["expires_at"].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, k.Clock.Now().Add(7*24*time.Hour), expiresAt, time.Second)

	// 通过守卫的高危操作（建接入码）不把记住窗口缩回 30 分钟。
	status, env = k.PostJSON("/api/v1/tokens", map[string]string{"name": "remembered"})
	require.Equal(t, http.StatusCreated, status, "%+v", env.Error)
	st = stepUpStatusOf(t, k)
	expiresAt, err = time.Parse(time.RFC3339, st["expires_at"].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, k.Clock.Now().Add(7*24*time.Hour), expiresAt, time.Second,
		"守卫续期只延长不缩短：记住窗口不被缩回 30 分钟")

	// 不带 remember_days 的现状路径：显式重验后 expires_at ≈30 分钟。
	k.Clock.Advance(61 * time.Second)
	code = sendStepUpCode(t, k)
	status, env = k.PostJSON("/api/v1/auth/step-up/verify", map[string]string{"code": code})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	st = stepUpStatusOf(t, k)
	expiresAt, err = time.Parse(time.RFC3339, st["expires_at"].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, k.Clock.Now().Add(30*time.Minute), expiresAt, time.Second)
}

// TestStepUpFlow_LockoutStillAllowsStopLoss 覆盖连续输错锁定：5 次错码后
// 429 step_up_locked（带 retry_after）并发告警邮件；锁定期间读写默认全拦
// （票 46），但止损照旧可用：权限拒绝与登录/登出免验证。
func TestStepUpFlow_LockoutStillAllowsStopLoss(t *testing.T) {
	k := stepUpKit(t)
	k.NewUser("stepup-lock@example.com", "password-123")
	// 先解锁创建 hook 接入码，再主动上锁并推进过发码冷却，进入“连续
	// 输错”的起点。
	firstCode := sendStepUpCode(t, k)
	status, env := k.PostJSON("/api/v1/auth/step-up/verify", map[string]string{"code": firstCode})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	hookToken := k.CreateAPIToken("stepup-lock machine")
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/auth/step-up/lock", k.Token, nil)
	require.Equal(t, http.StatusNoContent, status)
	k.Clock.Advance(61 * time.Second)

	code := sendStepUpCode(t, k)
	bad := wrongStepUpCode(code)
	k.Mail.Reset()
	for i := range 5 {
		status, env := k.PostJSON("/api/v1/auth/step-up/verify", map[string]string{"code": bad})
		if i < 4 {
			require.Equal(t, http.StatusBadRequest, status, "第 %d 次错码: %+v", i+1, env.Error)
			continue
		}
		require.Equal(t, http.StatusTooManyRequests, status)
		require.NotNil(t, env.Error)
		assert.Equal(t, model.CodeStepUpLocked, env.Error.Code)
		retry, ok := env.Meta["retry_after"].(float64)
		require.True(t, ok, "429 必须带 meta.retry_after")
		assert.Positive(t, retry)
	}

	// 告警邮件。
	sent := k.Mail.Sent()
	require.NotEmpty(t, sent)
	assert.Equal(t, mail.SubjectStepUpLocked, sent[len(sent)-1].Subject)

	// 锁定期间：高危端点 429 + retry_after。
	status, env = k.PostJSON("/api/v1/tokens", map[string]string{"name": "locked"})
	require.Equal(t, http.StatusTooManyRequests, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeStepUpLocked, env.Error.Code)
	retry, ok := env.Meta["retry_after"].(float64)
	require.True(t, ok)
	assert.Positive(t, retry)

	// 票 46（spec 决策 52 修订）：默认全拦——锁定期间读会话列表也 429
	// step_up_locked；止损通道由“拒绝权限放行 + 登录不受影响”体现。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/sessions", k.Token, nil)
	require.Equal(t, http.StatusTooManyRequests, status, "锁定时只读接口同样被拦")
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeStepUpLocked, env.Error.Code)

	// 止损照旧：挂起真实 hook 请求，锁定时拒绝权限仍然放行（允许仍被拦）。
	held := startHold(k, hookToken, bashHookBodyFor("stepup-lock-sess", "rm -rf /tmp/y"))
	uid := getUserIDByEmail(t, k, "stepup-lock@example.com")
	req := requestRowOf(t, k, uid)
	status, env = decideJSON(k, req.ID, map[string]any{"type": "deny"})
	require.Equal(t, http.StatusOK, status, "锁定期间拒绝权限必须放行: %+v", env.Error)
	<-held

	// 锁定期间退出另一条登录也放行（登录本身不受守卫影响）。
	_, otherEnv := k.LoginWithUA("stepup-lock@example.com", "password-123", "other-device")
	otherAccess, otherRefresh := testkit.TokenPair(t, otherEnv)
	status, env = k.DoJSON(http.MethodPost, "/api/v1/auth/logout", otherAccess, map[string]string{"refresh_token": otherRefresh})
	require.Equal(t, http.StatusNoContent, status, "锁定期间退出登录必须放行: %+v", env.Error)

	// 锁定到期自动恢复：可以重新发码。
	k.Clock.Advance(31 * time.Minute)
	status, env = k.PostJSON("/api/v1/auth/step-up/request", nil)
	require.Equal(t, http.StatusAccepted, status, "锁定到期后应允许重新发码: %+v", env.Error)
}

// TestStepUpFlow_PairingGuarded 覆盖设备配对（票 24 的 POST
// /agent/proxies/{id}/pair）：未解锁时在归属校验/转发之前被 403
// step_up_required 拦下；解锁后穿过守卫、经 WS 转发并取到代理回执。
func TestStepUpFlow_PairingGuarded(t *testing.T) {
	k := stepUpKit(t)
	k.NewUser("stepup-pair@example.com", "password-123")

	// 创建接入码本身也是高危操作：先解锁再建 purpose=agent 的 Token。
	code := sendStepUpCode(t, k)
	status, env := k.PostJSON("/api/v1/auth/step-up/verify", map[string]string{"code": code})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	status, env = k.PostJSON("/api/v1/tokens", map[string]any{"name": "远程代理", "purpose": "agent"})
	require.Equal(t, http.StatusCreated, status, "%+v", env.Error)
	var created struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &created))
	plain := created.Token
	require.NotEmpty(t, plain)
	publicID := plain[len("hermes_"):][:12]
	tokenID := agentTokenRowID(t, k, publicID)

	// 在线代理：配对请求要能等到 pair.result。
	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	body := map[string]any{
		"device_name":   "我的手机",
		"client_pubkey": "client-pub-b64",
		"client_proof":  "client-proof-hex",
	}

	// 主动上锁后：配对在归属校验与转发之前被守卫拦下。
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/auth/step-up/lock", k.Token, nil)
	require.Equal(t, http.StatusNoContent, status)
	status, env = k.PostJSON("/api/v1/agent/proxies/"+publicID+"/pair", body)
	require.Equal(t, http.StatusForbidden, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeStepUpRequired, env.Error.Code)

	// 冷却期过后重新验证：配对穿过守卫、经 WS 转发并返回代理回执。
	k.Clock.Advance(61 * time.Second)
	code = sendStepUpCode(t, k)
	status, env = k.PostJSON("/api/v1/auth/step-up/verify", map[string]string{"code": code})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)

	done := make(chan rawResult, 1)
	go func() {
		done <- doRawJSON(k, http.MethodPost, "/api/v1/agent/proxies/"+publicID+"/pair", k.Token, body)
	}()
	req := awaitPairRequestFrame(t, ws)
	assert.Equal(t, "我的手机", req.DeviceName)
	writeAgentFrame(t, ws, agentFrame{
		Type: "pair.result", Seq: 2, RequestID: req.RequestID,
		PairOK: true, DeviceID: "dev-1", ProxyPubKey: "proxy-pub", ProxyProof: "proxy-proof",
	})
	res := <-done
	require.Equal(t, http.StatusOK, res.status, "body: %s", string(res.body))
}

// TestStepUpFlow_ChangePasswordAndInstructionsGuarded 确认修改密码与插话
// 同样受守卫保护，而会话只读列表不受影响。
func TestStepUpFlow_ChangePasswordAndInstructionsGuarded(t *testing.T) {
	k := stepUpKit(t)
	k.NewUser("stepup-more@example.com", "password-123")

	status, env := k.PostJSON("/api/v1/auth/change-password", map[string]string{
		"current_password": "password-123",
		"new_password":     "password-456",
	})
	require.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, model.CodeStepUpRequired, env.Error.Code)

	// 票 70：给电脑上的对话留话走插话接口，守卫先于属主 404 拦截。
	status, env = k.PostJSON("/api/v1/agent/sessions/interject", map[string]string{
		"session_id": "any-session", "agent_id": "x", "text": "继续",
	})
	require.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, model.CodeStepUpRequired, env.Error.Code, "守卫先于属主 404 拦截，不泄露会话是否存在")
}
