// 会话消息 REST 与 messages.append 通道的黑盒用例（票 01）：
// 升级→auth→messages.append→落库加密→REST 增量读取→agent.message 事件。
package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// messages.append 帧的构造助手。
func appendFrameOf(seq int64, sessionID, text string) agentFrame {
	return agentFrame{
		Type:            "messages.append",
		Seq:             seq,
		ClaudeSessionID: sessionID,
		Messages: []agentIncomingMsg{{
			Role:        model.AgentMessageRoleUser,
			ContentType: model.AgentMessageContentTypeText,
			Text:        text,
			Seq:         1,
		}},
	}
}

// sessionMessagesPage 是 GET /sessions/{id}/messages 的 data 黑盒视图。
type sessionMessagesPage struct {
	Messages []struct {
		ID          string `json:"id"`
		Seq         int64  `json:"seq"`
		Role        string `json:"role"`
		ContentType string `json:"content_type"`
		Text        string `json:"text"`
		CreatedAt   string `json:"created_at"`
		// Origin 是消息来源标注（票 33）：空/local_window。
		Origin string `json:"origin"`
	} `json:"messages"`
	HasMore bool `json:"has_more"`
}

func sessionMessagesOf(t *testing.T, k *testkit.Kit, access, sessionID, after, limit string) sessionMessagesPage {
	t.Helper()
	status, env := k.DoJSON(http.MethodGet,
		"/api/v1/sessions/"+sessionID+"/messages?"+queryOf(after, limit), access, nil)
	require.Equal(t, http.StatusOK, status)
	require.True(t, env.Success, "GET messages 应成功: %+v", env.Error)
	var data sessionMessagesPage
	require.NoError(t, json.Unmarshal(env.Data, &data))
	return data
}

// queryOf 拼分页查询串。
func queryOf(after, limit string) string {
	q := ""
	if after != "" {
		q += "after=" + after
	}
	if limit != "" {
		if q != "" {
			q += "&"
		}
		q += "limit=" + limit
	}
	return q
}

// messages.append 通道用例：认证后发 messages.append 批量消息，
// 服务端分配服务端 seq、加密落库，REST 增量读回，重放同一帧 seq 只落一行。
func TestAgentWS_MessagesAppendRoundtrip(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, _, userID := newAgentUser(t, k, "agent-msg@example.com")
	sessionID := uuid.NewString()
	seedAgentSession(t, k, userID, sessionID, "claude-sess-1")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)

	// 两帧：1 条 + 2 条 → 服务端 seq 1、2、3。
	writeAgentFrame(t, ws, appendFrameOf(1, sessionID, "你好，代理"))
	writeAgentFrame(t, ws, twoMsgFrameOf(2, sessionID))

	// REST 增量读取：全部 3 条按 seq 升序，has_more=false。
	var page sessionMessagesPage
	require.Eventually(t, func() bool {
		page = sessionMessagesOf(t, k, access, sessionID, "0", "50")
		return len(page.Messages) == 3
	}, 3*time.Second, 50*time.Millisecond)
	assert.Equal(t, int64(1), page.Messages[0].Seq)
	assert.Equal(t, "你好，代理", page.Messages[0].Text)
	assert.Equal(t, "user", page.Messages[0].Role)
	assert.Equal(t, "text", page.Messages[0].ContentType)
	assert.NotEmpty(t, page.Messages[0].ID)
	assert.NotEmpty(t, page.Messages[0].CreatedAt)
	assert.Equal(t, int64(3), page.Messages[2].Seq)
	assert.False(t, page.HasMore)

	// 重放第一帧（同一 seq）：幂等丢弃，仍然只有 3 行。
	writeAgentFrame(t, ws, appendFrameOf(1, sessionID, "你好，代理"))
	time.Sleep(300 * time.Millisecond)
	page = sessionMessagesOf(t, k, access, sessionID, "0", "50")
	assert.Len(t, page.Messages, 3, "重放同一帧 seq 只落一行")
	assert.False(t, page.HasMore)

	// 事件：agent.message 只带 claude_session_id 与 max_seq。
	var lastPayload map[string]any
	require.Eventually(t, func() bool {
		events, err := k.UserFeed.Since(context.Background(), userID, 0, 100)
		require.NoError(t, err)
		for _, ev := range events {
			if ev.Type == string(model.UserEventAgentMessage) {
				lastPayload = ev.Payload
			}
		}
		return lastPayload != nil
	}, 3*time.Second, 50*time.Millisecond)
	require.NotNil(t, lastPayload)
	assert.Equal(t, sessionID, lastPayload["claude_session_id"])
	assert.Equal(t, float64(3), lastPayload["max_seq"], "max_seq 是该会话当前最大服务端 seq")
}

// twoMsgFrameOf 构造一帧两条消息的 messages.append。
func twoMsgFrameOf(seq int64, sessionID string) agentFrame {
	return agentFrame{
		Type:            "messages.append",
		Seq:             seq,
		ClaudeSessionID: sessionID,
		Messages: []agentIncomingMsg{
			{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText, Text: "回答一", Seq: 2},
			{Role: model.AgentMessageRoleAssistant, ContentType: model.AgentMessageContentTypeText, Text: "回答二", Seq: 3},
		},
	}
}

// 消息增量分页与属主隔离：after/limit 翻页、has_more 标记、别人的会话 404。
func TestSessionMessages_PaginationAndOwnership(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, _, userID := newAgentUser(t, k, "agent-page@example.com")
	// 另一个属主：k.Token 切走，之后用显式 token 访问。
	otherAccess := k.NewUser("agent-page-other@example.com", "pw-12345678")

	sessionID := uuid.NewString()
	seedAgentSession(t, k, userID, sessionID, "claude-sess-page")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	for seq := int64(1); seq <= 3; seq++ {
		writeAgentFrame(t, ws, twoMsgFrameOf(seq, sessionID))
	}

	// 共 6 条：limit=4 → 第一页 4 条 has_more=true。
	var page sessionMessagesPage
	require.Eventually(t, func() bool {
		page = sessionMessagesOf(t, k, access, sessionID, "0", "4")
		return len(page.Messages) == 4
	}, 3*time.Second, 50*time.Millisecond)
	assert.True(t, page.HasMore)
	for i, m := range page.Messages {
		assert.Equal(t, int64(i+1), m.Seq, "按 seq 升序")
	}

	// after=4 → 剩余 2 条 has_more=false。
	page = sessionMessagesOf(t, k, access, sessionID, "4", "4")
	require.Len(t, page.Messages, 2)
	assert.Equal(t, int64(5), page.Messages[0].Seq)
	assert.False(t, page.HasMore)

	// after=6 → 空页。
	page = sessionMessagesOf(t, k, access, sessionID, "6", "4")
	assert.Empty(t, page.Messages)
	assert.False(t, page.HasMore)

	// 别人的会话 404；不存在的会话同样 404（不泄露存在性）。
	status, env := k.DoJSON(http.MethodGet,
		"/api/v1/sessions/"+sessionID+"/messages", otherAccess, nil)
	require.Equal(t, http.StatusNotFound, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "not_found", env.Error.Code)

	status, env = k.DoJSON(http.MethodGet,
		"/api/v1/sessions/"+uuid.NewString()+"/messages", access, nil)
	require.Equal(t, http.StatusNotFound, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "not_found", env.Error.Code)
}
