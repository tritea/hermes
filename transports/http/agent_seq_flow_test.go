// seq/水位一致性的黑盒回归（票 07）：保活帧计入 seq——ping 夹在两条
// messages.append 之间，两条消息都必须落库（修复前第二条被静默丢弃，
// UI 上表现为“第二轮回复有时整条消失”）。
package http_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
)

func TestAgentWS_PingConsumesSeqBetweenAppends(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, _, userID := newAgentUser(t, k, "seq-ping@example.com")
	sessionID := uuid.NewString()
	seedAgentSession(t, k, userID, sessionID, "claude-sess-seq")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)

	// 保活间隔消耗了 seq 1、2；两条消息夹着一个 ping（seq=4）。
	writeAgentFrame(t, ws, agentFrame{Type: "ping", Seq: 1})
	writeAgentFrame(t, ws, agentFrame{Type: "ping", Seq: 2})
	writeAgentFrame(t, ws, appendFrameOf(3, sessionID, "第一条"))
	writeAgentFrame(t, ws, agentFrame{Type: "ping", Seq: 4})
	writeAgentFrame(t, ws, appendFrameOf(5, sessionID, "第二条"))

	var page sessionMessagesPage
	require.Eventually(t, func() bool {
		page = sessionMessagesOf(t, k, access, sessionID, "0", "50")
		return len(page.Messages) == 2
	}, 3*time.Second, 50*time.Millisecond, "ping 间隔两侧的两条 append 都必须落库")
	assert.Equal(t, "第一条", page.Messages[0].Text)
	assert.Equal(t, "第二条", page.Messages[1].Text)
}
