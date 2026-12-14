// 消息来源标注的黑盒链路（票 33）：代理经 messages.append 上传带
// origin=local_window 的消息 → 落 origin 列 → REST 读回带同名键（网页据此
// 渲染“本机窗口”徽标）；词汇外的 origin 整帧拒收。
package http_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
)

// TestAgentSessionMessages_OriginRoundtrip 线上形态的 origin 全链路。
func TestAgentSessionMessages_OriginRoundtrip(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, _, userID := newAgentUser(t, k, "origin-flow@example.com")
	seedAgentSession(t, k, userID, "row-origin", "origin-sid")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, agentFrame{Type: "messages.append", Seq: 1,
		ClaudeSessionID: "row-origin",
		Messages: []agentIncomingMsg{
			{Role: "user", ContentType: "text", Text: "旧窗口写下的消息",
				CreatedAt: "2026-12-14T10:00:00Z", Origin: "local_window"},
			{Role: "assistant", ContentType: "text", Text: "旧窗口里的回答",
				CreatedAt: "2026-12-14T10:00:05Z"},
		}})

	// agent.message 事件驱动增量拉取：两条消息都落库，origin 各自带/不带。
	require.Eventually(t, func() bool {
		page := sessionMessagesOf(t, k, access, "row-origin", "0", "50")
		return len(page.Messages) == 2
	}, 5*time.Second, 20*time.Millisecond)

	page := sessionMessagesOf(t, k, access, "row-origin", "0", "50")
	require.Len(t, page.Messages, 2)
	first, second := page.Messages[0], page.Messages[1]
	assert.Equal(t, "旧窗口写下的消息", first.Text)
	assert.Equal(t, "local_window", first.Origin, "origin 应随消息落库并读回")
	assert.Equal(t, "", second.Origin, "空 origin 照常落库读回为空串")

	// 词汇外的 origin：invalid_frame 错误帧，不落库。
	ws2 := dialAgentWS(t, k)
	authenticate(t, ws2, plain)
	writeAgentFrame(t, ws2, agentFrame{Type: "messages.append", Seq: 1,
		ClaudeSessionID: "row-origin",
		Messages: []agentIncomingMsg{
			{Role: "user", ContentType: "text", Text: "来源标注拼错了", Origin: "browser"},
		}})
	f, err := readAgentFrame(t, ws2)
	require.NoError(t, err)
	assert.Equal(t, "error", f.Type)
	assert.Equal(t, "invalid_frame", f.Error)
	page = sessionMessagesOf(t, k, access, "row-origin", "0", "50")
	assert.Len(t, page.Messages, 2, "词汇外的批次不得落库")
}
