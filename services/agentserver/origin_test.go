// messages.append 的 origin 字段用例（票 33）：来源标注是封闭词汇（空/
// local_window）——合法取值随消息落仓储，词汇外整帧拒收（invalid_frame，
// 与 role/content_type 同一口径）。
package agentserver_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

func TestHandleConnection_AppendOriginClosedVocab(t *testing.T) {
	h := newHarness(t)
	h.connect(t)

	// 合法取值：origin 随消息透传仓储。
	h.conn.push(agentserver.Frame{Type: agentserver.FrameMessagesAppend, Seq: 1,
		ClaudeSessionID: "sess-a",
		Messages: []agentserver.IncomingMessage{
			{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
				Text: "旧窗口写下的消息", Origin: agentserver.MessageOriginLocalWindow},
		}})
	require.Eventually(t, func() bool { return h.store.callCount() == 1 }, time.Second, 5*time.Millisecond)
	stored := h.store.lastMessages()
	require.Len(t, stored, 1)
	assert.Equal(t, agentserver.MessageOriginLocalWindow, stored[0].Origin, "origin 应随消息落仓储")

	// 词汇外的 origin：整帧拒收，不落库。
	h.conn.push(agentserver.Frame{Type: agentserver.FrameMessagesAppend, Seq: 2,
		ClaudeSessionID: "sess-a",
		Messages: []agentserver.IncomingMessage{
			{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
				Text: "来源标注拼错了", Origin: "local  window"},
		}})
	// 帧序：connect 留下的 auth_ok + 本次错误帧——取最后一帧断言。
	frames := h.conn.awaitFrames(t, 2)
	last := frames[len(frames)-1]
	assert.Equal(t, agentserver.FrameError, last.Type)
	assert.Equal(t, "invalid_frame", last.Error)
	assert.Equal(t, 1, h.store.callCount(), "词汇外的批次不得落库")

	// 空 origin（实时会话流）：合法，照常落库。
	h.conn.push(agentserver.Frame{Type: agentserver.FrameMessagesAppend, Seq: 2,
		ClaudeSessionID: "sess-a",
		Messages: []agentserver.IncomingMessage{
			{Role: model.AgentMessageRoleAssistant, ContentType: model.AgentMessageContentTypeText,
				Text: "实时流消息"},
		}})
	require.Eventually(t, func() bool { return h.store.callCount() == 2 }, time.Second, 5*time.Millisecond)
	stored = h.store.lastMessages()
	require.Len(t, stored, 1)
	assert.Empty(t, stored[0].Origin, "空 origin 合法（实时会话流）")
}
