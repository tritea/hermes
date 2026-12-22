// 对话列表与详情 conversation 块的 last_prompt（票 72）黑盒用例：经生产
// WS 通道落库用户消息，列表条目与详情都带最近一条用户提问（插话前缀
// 剥掉、多行折叠、超长截断、工具结果不算、没有消息为空串）。
package http_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

func TestAgentConversations_LastPromptFlow(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, userID := newAgentUser(t, k, "conv-last-prompt@example.com")
	hooksPlain := k.CreateAPIToken("本机 hook")
	hooksTokenID := agentTokenRowID(t, k, hooksPlain[len("hermes_"):][:12])

	key1 := uuid.NewString()
	key2 := uuid.NewString()
	key3 := uuid.NewString()
	// 1) 本机行 + 跟随网页行（同会话键）：消息只挂网页行。
	seedConversationSession(t, k, model.ClaudeSession{
		ID: "conv-local-1", UserID: userID, APITokenID: hooksTokenID,
		SessionKey: key1, CWD: remoteFolder, ProjectName: "demo",
		State: model.ClaudeSessionStateRunning,
	})
	seedConversationSession(t, k, model.ClaudeSession{
		ID: "conv-web-1", UserID: userID, APITokenID: tokenID,
		SessionKey: key1, CWD: remoteFolder, ProjectName: "demo",
		State: model.ClaudeSessionStateIdle, ViewOnly: true, FollowsSessionID: "conv-local-1",
	})
	// 2) 超长提问的网页对话。
	seedConversationSession(t, k, model.ClaudeSession{
		ID: "conv-web-2", UserID: userID, APITokenID: tokenID,
		SessionKey: key2, CWD: remoteFolder, ProjectName: "demo",
		State: model.ClaudeSessionStateIdle,
	})
	// 3) 尚未同步消息的网页对话。
	seedConversationSession(t, k, model.ClaudeSession{
		ID: "conv-web-3", UserID: userID, APITokenID: tokenID,
		SessionKey: key3, CWD: remoteFolder, ProjectName: "demo",
		State: model.ClaudeSessionStateIdle,
	})

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, agentFrame{
		Type: "messages.append", Seq: 1, ClaudeSessionID: "conv-web-1",
		Messages: []agentIncomingMsg{
			{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText, Text: "第一条提问"},
			{Role: model.AgentMessageRoleAssistant, ContentType: model.AgentMessageContentTypeText, Text: "回答"},
			{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText, Text: "第二条\n  多行"},
			{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText, Text: "工具结果：ok"},
			{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
				Text: model.InstructionDeliveryHead + "\n继续查日志"},
			{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText, Text: "工具出错："},
		},
	})
	writeAgentFrame(t, ws, agentFrame{
		Type: "messages.append", Seq: 2, ClaudeSessionID: "conv-web-2",
		Messages: []agentIncomingMsg{{
			Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: strings.Repeat("长", 130),
		}},
	})
	require.Eventually(t, func() bool {
		var n1, n2 int64
		k.DB.Model(&model.AgentMessage{}).Where("claude_session_id = ?", "conv-web-1").Count(&n1)
		k.DB.Model(&model.AgentMessage{}).Where("claude_session_id = ?", "conv-web-2").Count(&n2)
		return n1 == 6 && n2 == 1
	}, 3*time.Second, 50*time.Millisecond)

	// GET /agent/conversations：条目带 last_prompt。
	st, env := k.DoJSON(http.MethodGet,
		"/api/v1/agent/conversations?agent_id="+url.QueryEscape(publicID)+"&limit=100", access, nil)
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	var page struct {
		Items []struct {
			ID         string `json:"id"`
			LastPrompt string `json:"last_prompt"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &page))
	byID := map[string]string{}
	for _, it := range page.Items {
		byID[it.ID] = it.LastPrompt
	}
	require.Contains(t, byID, "conv-web-1")
	assert.Equal(t, "继续查日志", byID["conv-web-1"])
	assert.NotContains(t, byID, "conv-local-1", "本机行与跟随行归并成同一条")
	assert.Equal(t, strings.Repeat("长", 120)+"…", byID["conv-web-2"])
	assert.Empty(t, byID["conv-web-3"], "没有消息的对话为空串")

	// GET /sessions/{id} 的 conversation 块同样带 last_prompt（任一成员行）。
	for _, rowID := range []string{"conv-local-1", "conv-web-1"} {
		detail := sessionDetail(t, k, access, rowID)
		block := detail["conversation"].(map[string]any)
		assert.Equal(t, "继续查日志", block["last_prompt"], "详情 conversation 块（%s）", rowID)
	}
	detail := sessionDetail(t, k, access, "conv-web-2")
	assert.Equal(t, strings.Repeat("长", 120)+"…", detail["conversation"].(map[string]any)["last_prompt"])
	detail = sessionDetail(t, k, access, "conv-web-3")
	assert.Equal(t, "", detail["conversation"].(map[string]any)["last_prompt"])
}
