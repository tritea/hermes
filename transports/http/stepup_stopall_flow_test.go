// 止损通道的邮箱验证豁免（票 60 对照用例）：docs/plan/api.md 第 154 行写
// 明“打断/停止会话（interrupt/stop/stop-all）永远免拦截”，但门里此前只
// 放行了 /interrupt 与 /stop——邮箱验证上锁时单条“结束”可用、“停止全部”
// 却回 403/429。本用例钉住三条止损通道在锁定时都放行，读接口仍被拦。
package http_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

func TestStepUpGate_LockedAllowsStopChannels(t *testing.T) {
	k := stepUpKit(t)
	k.NewUser("stepup-stop-channels@example.com", "password-123")
	uid := getUserIDByEmail(t, k, "stepup-stop-channels@example.com")
	seedAgentSession(t, k, uid, "row-stop-channels", "sid-stop-channels")

	// 连续输错验证码把高危功能锁上（与 TestStepUpGate_LockedBlocksEverything
	// 同一做法）。
	code := sendStepUpCode(t, k)
	bad := wrongStepUpCode(code)
	for i := 0; i < 5; i++ {
		k.PostJSON("/api/v1/auth/step-up/verify", map[string]string{"code": bad})
	}

	// 对照：锁定时读接口仍被拦（止损豁免不是把整道门拆掉）。
	status, env := k.DoJSON(http.MethodGet, "/api/v1/sessions", k.Token, nil)
	require.Equal(t, http.StatusTooManyRequests, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeStepUpLocked, env.Error.Code)

	// 三条止损通道全部放行：interrupt、单条 stop、stop-all。它们各自的业务
	// 结果（如代理离线 409）不重要——这里只钉“不被验证门拦下”。
	for _, path := range []string{
		"/api/v1/sessions/row-stop-channels/interrupt",
		"/api/v1/sessions/row-stop-channels/stop",
		"/api/v1/agent/sessions/stop-all",
	} {
		status, env := k.DoJSON(http.MethodPost, path, k.Token, nil)
		assert.NotEqual(t, http.StatusTooManyRequests, status, "%s 是止损通道，锁定时也不得 429", path)
		assert.NotEqual(t, http.StatusForbidden, status, "%s 是止损通道，锁定时也不得 403", path)
		if env.Error != nil {
			assert.NotEqual(t, model.CodeStepUpLocked, env.Error.Code, path)
			assert.NotEqual(t, model.CodeStepUpRequired, env.Error.Code, path)
		}
	}
}
