// session.interrupt 的业务处理用例（票 21，spec 决策 33）：校验链与
// SendMessage 完全一致（属主 404 / source=agent / 代理在线 409），转发帧
// 按行 ID 与 claude 会话键定位。宿主复用 commands_test 的 commandHarness。
package agentserver_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services/agentserver"
)

// 转发：在线代理收到 interrupt 帧，带目标行 ID 与 claude 会话键。
func TestInterruptSession_ForwardsToOnlineAgent(t *testing.T) {
	h := newCommandHarness(t)
	h.connect(t)

	require.NoError(t, h.svc.InterruptSession(context.Background(), agentToken.UserID, "row-1"))
	frames := h.conn.awaitFrames(t, 2)
	last := frames[len(frames)-1]
	assert.Equal(t, agentserver.FrameSessionInterrupt, last.Type)
	assert.Equal(t, "sess-key-1", last.ClaudeSessionID, "代理按 claude 会话键定位本地进程")
	assert.Equal(t, "row-1", last.SessionRowID, "行 ID 让代理把上传帧挂回同一行")
}

// 拒绝矩阵与 SendMessage 同口径（api 契约的单一冲突语义）：别人的/不存在
// 的会话 404（不泄露存在性）；hook 会话与离线代理 409 agent_offline。
func TestInterruptSession_RejectMatrix(t *testing.T) {
	h := newCommandHarness(t)
	h.sessions.seed("row-hook", "hook-sess", `C:/work/demo`, "tok-hooks", model.APITokenPurposeHooks)
	h.sessions.seed("row-off", "off-sess", `C:/work/demo`, "tok-agent-off", model.APITokenPurposeAgent)
	h.connect(t) // 只有 tok-1 在线

	err := h.svc.InterruptSession(context.Background(), "user-other", "row-1")
	require.Error(t, err)
	assert.Equal(t, 404, statusOfErr(t, err))

	err = h.svc.InterruptSession(context.Background(), agentToken.UserID, "row-missing")
	require.Error(t, err)
	assert.Equal(t, 404, statusOfErr(t, err))

	err = h.svc.InterruptSession(context.Background(), agentToken.UserID, "row-hook")
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeAgentOffline, codeOfErr(t, err))

	err = h.svc.InterruptSession(context.Background(), agentToken.UserID, "row-off")
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeAgentOffline, codeOfErr(t, err))
}
