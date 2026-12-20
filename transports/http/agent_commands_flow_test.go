// 代理指令通道的黑盒用例（票 02）：whitelist.announce 登记、REST 发送 →
// WS 下发 → messages.append 回传 → REST 读回的集成环、session.state 落行、
// 代理离线的会话标记、source 读视图与出站帧的服务器 seq。
package http_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// seedAgentTokenSession 播种一条绑定指定 Token 的会话行：tokenID 决定
// source（agent 用途的 Token 行 → source=agent）。
func seedAgentTokenSession(t *testing.T, k *testkit.Kit, userID, rowID, sessionKey, tokenID string) {
	t.Helper()
	now := time.Now().UTC()
	sess := &model.ClaudeSession{
		ID:          rowID,
		UserID:      userID,
		APITokenID:  tokenID,
		SessionKey:  sessionKey,
		CWD:         `C:/work/demo`,
		State:       model.ClaudeSessionStateRunning,
		FirstSeenAt: now,
		CreatedAt:   now,
	}
	require.NoError(t, k.DB.Create(sess).Error)
}

// whitelistAnnounceOf 构造白名单上报帧（seq 由调用方按连接水位给）。
func whitelistAnnounceOf(seq int64) agentFrame {
	return agentFrame{
		Type:          "whitelist.announce",
		Seq:           seq,
		Folders:       []string{`C:/work/demo`, `C:/work/other`},
		ClaudeVersion: "2.1.91",
	}
}

// whitelist.announce：登记在注册表的连接上，代理可据此被 web 查询；帧本身
// 无回应（静默受理）。
func TestAgentWS_WhitelistAnnounceRecorded(t *testing.T) {
	k := testkit.New(t)
	_, plain, _, tokenID, _ := newAgentUser(t, k, "announce@example.com")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))

	require.Eventually(t, func() bool {
		_, ok := k.Agents.Announced(tokenID)
		return ok
	}, 2*time.Second, 20*time.Millisecond, "白名单上报应已登记")
	got, ok := k.Agents.Announced(tokenID)
	require.True(t, ok)
	assert.Equal(t, []string{`C:/work/demo`, `C:/work/other`}, got.Folders)
	assert.Equal(t, "2.1.91", got.ClaudeVersion)
}

// 集成环：REST 发送 → 代理 WS 收 message.send（带行 ID 与 claude 会话键、
// 服务器 seq）→ 代理回 messages.append → agent.message 事件 → REST 读回。
func TestAgentSessionMessages_SendRoundtrip(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, tokenID, userID := newAgentUser(t, k, "send-roundtrip@example.com")
	rowID := "row-roundtrip"
	seedAgentTokenSession(t, k, userID, rowID, "claude-sess-rt", tokenID)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)

	// REST 发送：204 无正文。
	status, env := k.DoJSON(http.MethodPost,
		"/api/v1/sessions/"+rowID+"/messages", access, map[string]any{"text": "帮我看看日志"})
	require.Equal(t, http.StatusNoContent, status)
	require.Nil(t, env.Error)

	// WS 下发：message.send 帧带 claude 会话键、目标行 ID、文本与服务器 seq。
	f, err := readCommandFrame(t, ws)
	require.NoError(t, err)
	assert.Equal(t, "message.send", f.Type)
	assert.Equal(t, "claude-sess-rt", f.ClaudeSessionID, "代理按 claude 会话键定位本地进程")
	assert.Equal(t, rowID, f.SessionRowID, "上传帧按行 ID 回挂")
	assert.Equal(t, "帮我看看日志", f.Text)
	assert.Greater(t, f.Seq, int64(0), "服务器出站帧带连接内 seq（代理入站幂等的依据）")

	// 代理回传：一帧 assistant 消息（seq 1）。
	writeAgentFrame(t, ws, agentFrame{Type: "messages.append", Seq: 1,
		ClaudeSessionID: rowID,
		Messages: []agentIncomingMsg{{
			Role: model.AgentMessageRoleAssistant, ContentType: model.AgentMessageContentTypeText,
			Text: "日志在第 42 行报错", Seq: 1, CreatedAt: "2026-12-10T08:00:00Z",
		}}})

	// REST 读回：消息落库且 created_at 采用代理上报的时刻。
	var page struct {
		Messages []struct {
			Seq       int64  `json:"seq"`
			Role      string `json:"role"`
			Text      string `json:"text"`
			CreatedAt string `json:"created_at"`
		} `json:"messages"`
		HasMore bool `json:"has_more"`
	}
	require.Eventually(t, func() bool {
		st, env2 := k.DoJSON(http.MethodGet,
			"/api/v1/sessions/"+rowID+"/messages?after=0&limit=50", access, nil)
		require.Equal(t, http.StatusOK, st)
		require.True(t, env2.Success)
		if err := json.Unmarshal(env2.Data, &page); err != nil {
			return false
		}
		return len(page.Messages) == 1
	}, 3*time.Second, 50*time.Millisecond)
	require.Len(t, page.Messages, 1)
	assert.Equal(t, "日志在第 42 行报错", page.Messages[0].Text)
	assert.Equal(t, "assistant", page.Messages[0].Role)
	assert.Contains(t, page.Messages[0].CreatedAt, "2026-12-10T08:00:00", "created_at 采用代理上报时刻")
}

// 发送端点的拒绝矩阵：别人的会话 404、hook 会话 409 agent_offline、
// 离线代理 409 agent_offline、空白文本 400。
func TestAgentSessionMessages_SendRejects(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, tokenID, userID := newAgentUser(t, k, "send-reject@example.com")
	rowID := "row-reject"
	seedAgentTokenSession(t, k, userID, rowID, "claude-sess-rj", tokenID)

	// 另一个用户的 hook 会话与另一条离线的代理会话。
	otherAccess := k.NewUser("send-reject-other@example.com", "pw-12345678")
	hooksToken := k.CreateAPIToken("本机 hook")
	seedAgentTokenSession(t, k, userID, "row-hooks", "hook-sess", agentTokenRowID(t, k, hooksToken[len("hermes_"):][:12]))
	seedAgentTokenSession(t, k, userID, "row-offline", "offline-sess", "ghost-token-id")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)

	// 空白文本 400（登录校验不依赖代理）。
	status, env := k.DoJSON(http.MethodPost,
		"/api/v1/sessions/"+rowID+"/messages", access, map[string]any{"text": "   "})
	require.Equal(t, http.StatusBadRequest, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "validation_failed", env.Error.Code)

	// 别人的会话 404（在线的代理也不能发别人的会话）。
	status, env = k.DoJSON(http.MethodPost,
		"/api/v1/sessions/"+rowID+"/messages", otherAccess, map[string]any{"text": "hi"})
	require.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "not_found", env.Error.Code)

	// hook 会话 409 agent_offline。
	status, env = k.DoJSON(http.MethodPost,
		"/api/v1/sessions/row-hooks/messages", access, map[string]any{"text": "hi"})
	require.Equal(t, http.StatusConflict, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "agent_offline", env.Error.Code)

	// 代理离线（Token 无连接）409 agent_offline。
	status, env = k.DoJSON(http.MethodPost,
		"/api/v1/sessions/row-offline/messages", access, map[string]any{"text": "hi"})
	require.Equal(t, http.StatusConflict, status)
	assert.Equal(t, "agent_offline", env.Error.Code)
}

// session.state：代理上报 exited → 行 ended + ended_at；上报新会话键
// （分叉续开）落到目标行；running 上报清 ended_at。
func TestAgentWS_SessionStateUpdatesRow(t *testing.T) {
	k := testkit.New(t)
	_, plain, _, tokenID, userID := newAgentUser(t, k, "state@example.com")
	seedAgentTokenSession(t, k, userID, "row-state", "claude-sess-st", tokenID)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)

	// 分叉续开：新会话键 + running（ended_at 应被清空——行是播种出来的）。
	writeAgentFrame(t, ws, agentFrame{Type: "session.state", Seq: 1,
		SessionRowID: "row-state", ClaudeSessionID: "forked-sid", State: "running"})
	require.Eventually(t, func() bool {
		var row model.ClaudeSession
		require.NoError(t, k.DB.Where("id = ?", "row-state").First(&row).Error)
		return row.SessionKey == "forked-sid"
	}, 2*time.Second, 20*time.Millisecond, "分叉出的新会话 ID 应落到目标行")

	// exited：行 ended + ended_at。
	writeAgentFrame(t, ws, agentFrame{Type: "session.state", Seq: 2,
		SessionRowID: "row-state", ClaudeSessionID: "forked-sid", State: "exited"})
	require.Eventually(t, func() bool {
		var row model.ClaudeSession
		require.NoError(t, k.DB.Where("id = ?", "row-state").First(&row).Error)
		return row.State == model.ClaudeSessionStateEnded && row.EndedAt != nil
	}, 2*time.Second, 20*time.Millisecond, "exited 应把行标记为 ended 并记结束时间点")
}

// 代理连接下线：该 Token 名下未结束的会话标记 ended（web 显示离线，
// 可 resume）——票 02 验收。
func TestAgentOffline_MarksSessionsEnded(t *testing.T) {
	k := testkit.New(t)
	_, plain, _, tokenID, userID := newAgentUser(t, k, "offline@example.com")
	seedAgentTokenSession(t, k, userID, "row-off", "claude-sess-off", tokenID)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	_ = ws.Close(websocket.StatusNormalClosure, "agent quit")

	require.Eventually(t, func() bool {
		var row model.ClaudeSession
		require.NoError(t, k.DB.Where("id = ?", "row-off").First(&row).Error)
		return row.State == model.ClaudeSessionStateEnded && row.EndedAt != nil
	}, 3*time.Second, 20*time.Millisecond, "代理下线应把运行中的会话标记 ended")
}

// source 读视图：agent 用途 Token 的行 source=agent，hook 行 source=hook
// （票 04 前端按它显示“对话”页签）。
func TestSessions_SourceInViews(t *testing.T) {
	k := testkit.New(t)
	access, _, _, tokenID, userID := newAgentUser(t, k, "source-view@example.com")
	hooksToken := k.CreateAPIToken("本机 hook")
	seedAgentTokenSession(t, k, userID, "row-agent-src", "a-sess", tokenID)
	seedAgentTokenSession(t, k, userID, "row-hook-src", "h-sess", agentTokenRowID(t, k, hooksToken[len("hermes_"):][:12]))

	st, env := k.DoJSON(http.MethodGet, "/api/v1/sessions/row-agent-src", access, nil)
	require.Equal(t, http.StatusOK, st)
	var detail struct {
		Source string `json:"source"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &detail))
	assert.Equal(t, "agent", detail.Source)

	st, env = k.DoJSON(http.MethodGet, "/api/v1/sessions/row-hook-src", access, nil)
	require.Equal(t, http.StatusOK, st)
	require.NoError(t, json.Unmarshal(env.Data, &detail))
	assert.Equal(t, "hook", detail.Source)
}
