// “本对话内不再询问”的服务器侧用例（票 28）：remember_tool 只在远程
// （agent）会话的 permission allow 上有效；决策经 AwaitResult 内存透传
// 给代理（不落库），本机 hook 会话用该字段按校验失败拒绝。
package requests_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// seedSessionWithPurpose 种一条带指定 Token 用途的会话行（视图查询与
// remember_tool 的来源判定都要它）。
func seedSessionWithPurpose(t *testing.T, db *gorm.DB, id, userID, tokenID, purpose string, now time.Time) {
	t.Helper()
	tok := model.APIToken{
		ID: tokenID, UserID: userID, Name: "远程助手", PublicID: tokenID[:12],
		SecretHash: []byte("x"), Purpose: purpose, CreatedAt: now,
	}
	require.NoError(t, db.Create(&tok).Error)
	sess := model.ClaudeSession{
		ID: id, UserID: userID, APITokenID: tokenID, SessionKey: id,
		State: model.ClaudeSessionStateWaiting, ProjectName: "hermes", CWD: "/x/hermes",
		FirstSeenAt: now, CreatedAt: now,
	}
	require.NoError(t, db.Create(&sess).Error)
}

// 远程会话：allow + remember_tool 通过校验，AwaitResult 带出同一个标记
// （持有调用据此在 permission.decision 帧回传代理）。
func TestApplyDecisionRememberToolRemoteSession(t *testing.T) {
	h := start(t)
	seedSessionWithPurpose(t, h.DB, "sess-agent-rem", h.UserID, "tok-agent-rem", model.APITokenPurposeAgent, h.Clock.Now())
	done, _ := h.awaitInBackground("sess-agent-rem")
	req := h.waitForPending(t, "sess-agent-rem")

	in := model.DecisionInput{Type: model.DecisionTypeAllow, RememberTool: true}
	_, err := h.Svc.ApplyDecision(context.Background(), h.UserID, req.ID, in, model.DecisionViaWeb)
	require.NoError(t, err)

	res := <-done
	assert.True(t, res.RememberTool, "remember_tool 必须经内存透传到持有调用")
	assert.Equal(t, model.HookResponseAllow, res.Response.Kind)
}

// 本机 hook 会话：remember_tool 不适用（校验失败），请求保持 pending，
// 之后仍可用普通 deny 收尾。
func TestApplyDecisionRememberToolRejectsHooksSession(t *testing.T) {
	h := start(t)
	seedSessionWithPurpose(t, h.DB, "sess-hook-rem", h.UserID, "tok-hook-rem", model.APITokenPurposeHooks, h.Clock.Now())
	done, _ := h.awaitInBackground("sess-hook-rem")
	req := h.waitForPending(t, "sess-hook-rem")

	in := model.DecisionInput{Type: model.DecisionTypeAllow, RememberTool: true}
	_, err := h.Svc.ApplyDecision(context.Background(), h.UserID, req.ID, in, model.DecisionViaWeb)
	require.Error(t, err)
	var svcErr *services.Error
	require.ErrorAs(t, err, &svcErr)
	assert.Equal(t, 400, svcErr.Status)
	assert.Equal(t, model.CodeValidationFailed, svcErr.Code)

	_, err = h.Svc.ApplyDecision(context.Background(), h.UserID, req.ID,
		model.DecisionInput{Type: model.DecisionTypeDeny}, model.DecisionViaWeb)
	require.NoError(t, err)
	<-done
}
