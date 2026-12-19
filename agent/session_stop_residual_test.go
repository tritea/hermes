// 票 60：session.stop 打到没有存活进程的行（远程助手重启后留下的空闲行）
// 按“已经结束”收——上报 session.state exited（行 ID 与会话键用帧里的值），
// 不再回 unknown_session 错误帧；本机审计照常落（与有进程的 stop 同口径，
// 票 23）。服务器侧据此把行收敛成“已结束”，网页置顶组里的行随之消失。
package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

func TestSessionStop_NoLiveProcessReportsExited(t *testing.T) {
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	auditLog, err := OpenAuditLog(auditPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = auditLog.Close() }) // Windows：句柄不关 TempDir 清不掉
	m, up := newTestManager(t, func(c *SessionConfig) { c.Audit = auditLog })

	m.HandleCommand(agentserver.Frame{
		Type:            agentserver.FrameSessionStop,
		SessionRowID:    "row-gone",
		ClaudeSessionID: "sid-gone",
		ClientIP:        "203.0.113.9",
	})

	// 恰好一帧：session.state exited，行 ID 与会话键照帧回带——服务器不再
	// 需要从错误帧里猜，直接按“已结束”收敛。
	frames := up.awaitFrames(t, 1)
	require.Len(t, frames, 1, "无存活进程的 stop 只应上报一帧状态，实际：%v", frameTypes(frames))
	assert.Equal(t, agentserver.FrameSessionState, frames[0].Type)
	assert.Equal(t, agentserver.SessionStateExited, frames[0].State)
	assert.Equal(t, "row-gone", frames[0].SessionRowID)
	assert.Equal(t, "sid-gone", frames[0].ClaudeSessionID)
	for _, f := range frames {
		assert.NotEqual(t, agentserver.FrameError, f.Type,
			"不再回 unknown_session 错误帧（空闲行点结束要能收敛成已结束）")
	}
	assert.Equal(t, 0, m.Count(), "本地句柄不受影响（行本来就不在场）")

	// 审计照常落：无存活进程的 stop 也是一次远程发起的停止（票 23）。
	raw, err := os.ReadFile(auditPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"action":"session.stop"`)
	assert.Contains(t, string(raw), `"session_row_id":"row-gone"`)
}
