// 一轮结束提醒的智能抑制（票 14，方案 2）黑盒用例：代理先 messages.append
// 上传本轮消息（user 消息即“本轮开始”），再上报 session.state idle。用户
// 在场活跃对话（间隔 ≤ turn_notice_idle_minutes，默认 10）不建提醒、不发
// 通知；离开后的第一轮结束（间隔 > 阈值）才提醒+通知；阈值 0 = 每轮都
// 提醒；设置经 PATCH /settings 被判定读取（落库生效）。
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

// runTurn 驱动一轮“活跃对话”：代理上传一条 user 消息与一条 assistant
// 回复（不填 created_at → 服务端按业务时钟盖时间戳），再上报 idle。
func runTurn(t *testing.T, ws *websocket.Conn, rowID, sessionKey string, seq *int64) {
	t.Helper()
	*seq++
	writeAgentFrame(t, ws, agentFrame{Type: "messages.append", Seq: *seq,
		ClaudeSessionID: rowID,
		Messages: []agentIncomingMsg{
			{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText, Text: "帮我看下这段日志", Seq: 1},
			{Role: model.AgentMessageRoleAssistant, ContentType: model.AgentMessageContentTypeText, Text: "看起来是空指针", Seq: 2},
		}})
	*seq++
	writeAgentFrame(t, ws, agentFrame{Type: "session.state", Seq: *seq,
		SessionRowID: rowID, ClaudeSessionID: sessionKey, State: "idle"})
}

// setRunning 上报 running，把行状态摆回迁移起点（running→idle 才提醒）。
func setRunning(t *testing.T, ws *websocket.Conn, rowID, sessionKey string, seq *int64) {
	t.Helper()
	*seq++
	writeAgentFrame(t, ws, agentFrame{Type: "session.state", Seq: *seq,
		SessionRowID: rowID, ClaudeSessionID: sessionKey, State: "running"})
}

// noticeCount 统计属主的提醒行数。
func noticeCount(t *testing.T, k *testkit.Kit, userID string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, k.DB.Model(&model.Notice{}).Where("user_id = ?", userID).Count(&n).Error)
	return n
}

// waitRowState 等行状态变为 want：行状态由单协程读循环顺序落库，下一帧
// 能被处理就证明上一帧的 notifyTurnFinished（含抑制判定）已经完成——
// 用它做同步点，“无提醒”的断言不靠睡眠赌时序。
func waitRowState(t *testing.T, k *testkit.Kit, rowID, want string) {
	t.Helper()
	require.Eventually(t, func() bool {
		var row model.ClaudeSession
		if err := k.DB.Where("id = ?", rowID).First(&row).Error; err != nil {
			return false
		}
		return row.State == want
	}, 2*time.Second, 20*time.Millisecond, "行状态应变为 %s", want)
}

// TestAgentWS_TurnNoticeSuppression 抑制的完整链路：活跃轮（间隔 < 阈值）
// 无提醒；user 消息时间改老后（离开超过阈值）的第一轮结束产生提醒+通知
// 出站行；阈值 PATCH 成 0 后活跃轮也提醒。
func TestAgentWS_TurnNoticeSuppression(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, tokenID, userID := newAgentUser(t, k, "turn-suppress@example.com")
	const (
		rowID      = "row-suppress"
		sessionKey = "claude-suppress-sid"
	)
	seedAgentTokenSession(t, k, userID, rowID, sessionKey, tokenID)

	// 打开邮件渠道：通知出站行才会入队（渠道全关时没有行）。
	status, env := k.DoJSON(http.MethodPatch, "/api/v1/settings", access,
		map[string]any{"notify_email": true})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)

	// —— 活跃轮：user 消息刚落、间隔 ≈ 0 < 默认阈值 10 分钟 → 抑制 ——
	seq := int64(0)
	runTurn(t, ws, rowID, sessionKey, &seq)
	waitRowState(t, k, rowID, model.ClaudeSessionStateIdle)
	setRunning(t, ws, rowID, sessionKey, &seq)
	waitRowState(t, k, rowID, model.ClaudeSessionStateRunning)
	assert.Equal(t, int64(0), noticeCount(t, k, userID), "活跃轮（间隔 < 阈值）不建提醒")

	// —— 离开后的第一轮：把 user 消息时间改老（11 分钟前 > 阈值）→ 提醒 ——
	old := k.Clock.Now().Add(-11 * time.Minute)
	require.NoError(t, k.DB.Model(&model.AgentMessage{}).
		Where("claude_session_id = ? AND role = ?", rowID, model.AgentMessageRoleUser).
		Update("created_at", old).Error)
	seq++
	writeAgentFrame(t, ws, agentFrame{Type: "session.state", Seq: seq,
		SessionRowID: rowID, ClaudeSessionID: sessionKey, State: "idle"})
	waitRowState(t, k, rowID, model.ClaudeSessionStateIdle)
	require.Eventually(t, func() bool {
		return noticeCount(t, k, userID) == 1
	}, 2*time.Second, 20*time.Millisecond, "离开超过阈值的第一轮结束应创建提醒")

	// 提醒正文是本轮 assistant 终稿；通知出站行立即入队（无挂起窗口）。
	var notice model.Notice
	require.NoError(t, k.DB.Where("user_id = ?", userID).First(&notice).Error)
	assert.Equal(t, model.NoticeKindTurnFinished, notice.Kind)
	status, env = k.DoJSON(http.MethodGet, "/api/v1/notices?page=1&limit=20", access, nil)
	require.Equal(t, http.StatusOK, status)
	var list struct {
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &list))
	require.Len(t, list.Items, 1)
	assert.Equal(t, "看起来是空指针", list.Items[0]["body"], "正文是本轮 assistant 回复")

	var out model.NotificationOutbox
	require.NoError(t, k.DB.Where("ref_type = ? AND ref_id = ?",
		model.OutboxRefTypeNotice, notice.ID).First(&out).Error)
	assert.Equal(t, model.OutboxKindNoticeFinished, out.Kind)
	assert.Equal(t, model.OutboxChannelEmail, out.Channel)
	assert.Equal(t, model.OutboxStatusPending, out.Status)

	// —— 阈值设 0（PATCH /settings 落库）：之后活跃轮也每轮提醒 ——
	status, env = k.DoJSON(http.MethodPatch, "/api/v1/settings", access,
		map[string]any{"turn_notice_idle_minutes": 0})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	assert.Equal(t, float64(0), settingsOf(t, k)["turn_notice_idle_minutes"], "PATCH 应落库生效")

	setRunning(t, ws, rowID, sessionKey, &seq)
	waitRowState(t, k, rowID, model.ClaudeSessionStateRunning)
	runTurn(t, ws, rowID, sessionKey, &seq)
	waitRowState(t, k, rowID, model.ClaudeSessionStateIdle)
	require.Eventually(t, func() bool {
		return noticeCount(t, k, userID) == 2
	}, 2*time.Second, 20*time.Millisecond, "阈值 0：活跃轮也创建提醒")
}

// TestAgentWS_TurnNoticeSuppression_BackgroundTurnWithoutUserMessage 无 user
// 消息（后台触发的会话）：按“宁多勿漏”创建提醒。既有链路（票 06 的
// TestAgentWS_TurnFinishedNoticeOnIdleTransition 就是不带 user 消息的链路）
// 继续回归，这里把该语义显式钉死。
func TestAgentWS_TurnNoticeSuppression_BackgroundTurnWithoutUserMessage(t *testing.T) {
	k := testkit.New(t)
	_, plain, _, tokenID, userID := newAgentUser(t, k, "turn-background@example.com")
	const (
		rowID      = "row-background"
		sessionKey = "claude-background-sid"
	)
	seedAgentTokenSession(t, k, userID, rowID, sessionKey, tokenID)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)

	writeAgentFrame(t, ws, agentFrame{Type: "messages.append", Seq: 1,
		ClaudeSessionID: rowID,
		Messages: []agentIncomingMsg{{
			Role: model.AgentMessageRoleAssistant, ContentType: model.AgentMessageContentTypeText,
			Text: "定时任务完成", Seq: 1,
		}}})
	writeAgentFrame(t, ws, agentFrame{Type: "session.state", Seq: 2,
		SessionRowID: rowID, ClaudeSessionID: sessionKey, State: "idle"})

	require.Eventually(t, func() bool {
		return noticeCount(t, k, userID) == 1
	}, 2*time.Second, 20*time.Millisecond, "无 user 消息的后台轮应创建提醒（宁多勿漏）")
}

// TestSettingsFlow_TurnNoticeIdleMinutes 设置契约（票 14）：默认 10、PATCH
// 落库、越界 400 validation_failed 带字段明细且不落库。
func TestSettingsFlow_TurnNoticeIdleMinutes(t *testing.T) {
	k := testkit.New(t)
	access := k.NewUser("settings-turn-notice@example.com", "password-123")

	// 默认值 10。
	assert.Equal(t, float64(10), settingsOf(t, k)["turn_notice_idle_minutes"])

	// 合法值落库。
	status, env := k.DoJSON(http.MethodPatch, "/api/v1/settings", access,
		map[string]any{"turn_notice_idle_minutes": 45})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	assert.Equal(t, float64(45), settingsOf(t, k)["turn_notice_idle_minutes"])

	// 越界 400：details 指到该字段，非法值不落库。
	status, env = k.DoJSON(http.MethodPatch, "/api/v1/settings", access,
		map[string]any{"turn_notice_idle_minutes": 1441})
	require.Equal(t, http.StatusBadRequest, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "validation_failed", env.Error.Code)
	require.Len(t, env.Error.Details, 1)
	assert.Equal(t, "turn_notice_idle_minutes", env.Error.Details[0].Field)
	assert.Equal(t, float64(45), settingsOf(t, k)["turn_notice_idle_minutes"], "非法值不落库")
}
