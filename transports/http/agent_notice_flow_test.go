// 一轮结束提醒的黑盒用例（票 06，spec 3 决策 10）：代理在轮边界先
// messages.append 上传 assistant 文本，再上报 session.state idle。服务端
// 只在 running/waiting→idle 的迁移上创建 turn_finished 提醒并立即通知
// （无挂起窗口）；idle→idle、ended→idle 的重报不重复提醒——代理重连会
// 重报当前状态，不能因此刷提醒。
package http_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// TestAgentWS_TurnFinishedNoticeOnIdleTransition 一轮结束提醒的完整链路：
// 行先造 running（服务器行）→ 代理上传 assistant 文本 → 上报 idle →
// 提醒出现、正文是最后一条 assistant 文本、通知出站行立即入队；随后
// 重复 idle 与 ended 后的 idle 都不新增提醒。
func TestAgentWS_TurnFinishedNoticeOnIdleTransition(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, tokenID, userID := newAgentUser(t, k, "turn-notice@example.com")
	const (
		rowID      = "row-notice"
		sessionKey = "claude-notice-sid"
		body       = "本轮已完成：报告在 /tmp/report.md"
	)
	seedAgentTokenSession(t, k, userID, rowID, sessionKey, tokenID)

	// 打开邮件渠道：通知出站行才会入队（渠道全关时没有行）。
	status, env := k.DoJSON(http.MethodPatch, "/api/v1/settings", access,
		map[string]any{"notify_email": true})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)

	// messages.append 的 claude_session_id 是会话行 ID（票 01 契约）；
	// session.state 的 claude_session_id 是 claude 会话键。两者在代理侧
	// 同一出站队列里按“先 append、后 state”的顺序发出（agent/session.go
	// 的 result 分支），所以提醒能读到刚上传的文本。
	writeAgentFrame(t, ws, agentFrame{Type: "messages.append", Seq: 1,
		ClaudeSessionID: rowID,
		Messages: []agentIncomingMsg{{
			Role: model.AgentMessageRoleAssistant, ContentType: model.AgentMessageContentTypeText,
			Text: body, Seq: 1, CreatedAt: "2026-12-10T08:00:00Z",
		}}})
	require.Eventually(t, func() bool {
		var n int64
		k.DB.Model(&model.AgentMessage{}).Where("claude_session_id = ?", rowID).Count(&n)
		return n == 1
	}, 2*time.Second, 20*time.Millisecond, "assistant 文本应先落库")

	writeAgentFrame(t, ws, agentFrame{Type: "session.state", Seq: 2,
		SessionRowID: rowID, ClaudeSessionID: sessionKey, State: "idle"})

	// running→idle：提醒行出现，正文取刚上传的 assistant 文本。
	var notice model.Notice
	require.Eventually(t, func() bool {
		err := k.DB.Where("user_id = ? AND claude_session_id = ?", userID, sessionKey).
			First(&notice).Error
		return err == nil
	}, 2*time.Second, 20*time.Millisecond, "running→idle 应创建 turn_finished 提醒")
	assert.Equal(t, model.NoticeKindTurnFinished, notice.Kind)

	// REST 列表同形：提醒可见、正文是刚上传的 assistant 文本（读后解密；
	// 直接读库拿到的是密文，正文只能经接口断言）。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/notices?page=1&limit=20", access, nil)
	require.Equal(t, http.StatusOK, status)
	var list struct {
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &list))
	require.Len(t, list.Items, 1)
	assert.Equal(t, model.NoticeKindTurnFinished, list.Items[0]["kind"])
	assert.Equal(t, body, list.Items[0]["body"], "正文是最后一条 assistant 回复")
	noticeID := list.Items[0]["id"].(string)

	// 通知出站行已入队：email 渠道、pending、not_before 是“现在”（无挂起窗口）。
	var out model.NotificationOutbox
	require.NoError(t, k.DB.Where("ref_type = ? AND ref_id = ?",
		model.OutboxRefTypeNotice, noticeID).First(&out).Error)
	assert.Equal(t, model.OutboxKindNoticeFinished, out.Kind)
	assert.Equal(t, model.OutboxChannelEmail, out.Channel)
	assert.Equal(t, model.OutboxStatusPending, out.Status)
	assert.True(t, out.NotBefore.Equal(k.Clock.Now()), "无挂起窗口：not_before 应为现在")

	noticeCount := func() int64 {
		var n int64
		k.DB.Model(&model.Notice{}).Where("user_id = ?", userID).Count(&n)
		return n
	}
	waitRowState := func(want string) {
		t.Helper()
		require.Eventually(t, func() bool {
			var row model.ClaudeSession
			if err := k.DB.Where("id = ?", rowID).First(&row).Error; err != nil {
				return false
			}
			return row.State == want
		}, 2*time.Second, 20*time.Millisecond, "行状态应变为 %s", want)
	}

	// 重报 idle：idle→idle 不提醒。随后 running 只用来确认前一帧已处理完。
	writeAgentFrame(t, ws, agentFrame{Type: "session.state", Seq: 3,
		SessionRowID: rowID, ClaudeSessionID: sessionKey, State: "idle"})
	writeAgentFrame(t, ws, agentFrame{Type: "session.state", Seq: 4,
		SessionRowID: rowID, ClaudeSessionID: sessionKey, State: "running"})
	waitRowState(model.ClaudeSessionStateRunning)
	assert.Equal(t, int64(1), noticeCount(), "idle→idle 重报不新增提醒")

	// 行改成 ended 后重报 idle：ended→idle 不提醒（重连纠正离线标记的路径）。
	require.NoError(t, k.DB.Model(&model.ClaudeSession{}).Where("id = ?", rowID).
		Update("state", model.ClaudeSessionStateEnded).Error)
	writeAgentFrame(t, ws, agentFrame{Type: "session.state", Seq: 5,
		SessionRowID: rowID, ClaudeSessionID: sessionKey, State: "idle"})
	writeAgentFrame(t, ws, agentFrame{Type: "session.state", Seq: 6,
		SessionRowID: rowID, ClaudeSessionID: sessionKey, State: "running"})
	waitRowState(model.ClaudeSessionStateRunning)
	assert.Equal(t, int64(1), noticeCount(), "ended→idle 重报不新增提醒")
}
