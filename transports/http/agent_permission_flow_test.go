// 权限转发的黑盒用例（票 03）：代理 WS 的 permission.request → 复用现有
// 请求审批域落请求行（kind=permission，web 零新增 UI）→ REST 决策 →
// permission.decision 回执（allow 回填原样 input / deny 带附言 / 超时恒拒
// 附“审批超时”且会话不停）→ 断联不提前拒绝、决策经离线队列重连补投 →
// session.start 下发帧没有任何 bypassPermissions 通道。
package http_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// pendingPermissionID 经 REST 取当前 pending 的请求行 ID（web 收件箱的
// 同一条路径）。
func pendingPermissionID(t *testing.T, k *testkit.Kit, access, rowID string) string {
	t.Helper()
	var got string
	require.Eventually(t, func() bool {
		st, env := k.DoJSON("GET", "/api/v1/requests?status=pending&session_id="+rowID, access, nil)
		if st != 200 {
			return false
		}
		var page struct {
			Items []struct {
				ID     string `json:"id"`
				Kind   string `json:"kind"`
				Status string `json:"status"`
			} `json:"items"`
		}
		if err := json.Unmarshal(env.Data, &page); err != nil {
			return false
		}
		for _, it := range page.Items {
			if it.Kind == model.RequestKindPermission && it.Status == model.RequestStatusPending {
				got = it.ID
				return true
			}
		}
		return false
	}, 3*time.Second, 20*time.Millisecond, "权限请求必须落成 pending 请求行（web 收件箱可见）")
	return got
}

// readDecision 读帧直到出现决策帧（跳过并发到达的保活与状态帧）。
func readDecision(t *testing.T, ws *websocket.Conn) agentFrame {
	t.Helper()
	for range 20 {
		f, err := readAgentFrame(t, ws)
		if err != nil {
			t.Fatalf("读决策帧失败: %v", err)
		}
		if f.Type == "permission.decision" {
			return f
		}
	}
	t.Fatal("没有等到 permission.decision 帧")
	return agentFrame{}
}

// 权限转发全链路（allow）：permission.request → pending 请求行（会话关联、
// 高风险标记照评）→ web REST 决策 allow → 决策帧 allow + updatedInput
// 原样回填（claude 端以此放行工具调用）。
func TestAgentPermission_AllowFlow(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, tokenID, userID := newAgentUser(t, k, "perm-allow@example.com")
	rowID := "row-perm-allow"
	seedAgentTokenSession(t, k, userID, rowID, "claude-perm-allow", tokenID)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)

	writeAgentFrame(t, ws, agentFrame{Type: "permission.request", Seq: 1,
		SessionRowID: rowID, ClaudeSessionID: "claude-perm-allow",
		ToolUseID: "call_allow_1", ToolName: "Bash",
		ToolInput: json.RawMessage(`{"command":"rm -rf build","description":"清理构建产物"}`),
	})

	requestID := pendingPermissionID(t, k, access, rowID)

	// 行按权限请求落库：kind、会话行关联、摘要取命令文本、高风险标记照评。
	var row model.Request
	require.NoError(t, k.DB.Where("id = ?", requestID).First(&row).Error)
	assert.Equal(t, model.RequestKindPermission, row.Kind)
	assert.Equal(t, rowID, row.ClaudeSessionID, "请求挂代理托管的会话行")
	assert.Contains(t, row.Summary, "rm -rf build")
	assert.Contains(t, row.RiskFlags, model.RiskFlagRecursiveDelete, "高风险写法照现有评估")

	// web 审批 allow（现有决策 REST，零新增 UI）。
	st, env := k.DoJSON("POST", "/api/v1/requests/"+requestID+"/decision", access,
		map[string]any{"type": "allow"})
	require.Equal(t, 200, st)
	require.True(t, env.Success)

	// 决策回执：allow + updatedInput 原样回填。
	f := readDecision(t, ws)
	assert.Equal(t, "call_allow_1", f.ToolUseID)
	assert.Equal(t, "allow", f.Decision)
	assert.Empty(t, f.Message)
	assert.False(t, f.Interrupt)
	assert.JSONEq(t, `{"command":"rm -rf build","description":"清理构建产物"}`, string(f.UpdatedInput),
		"updatedInput 必须是请求里的原样 input")

	// 行终态 approved，回执记 sent（回执经代理写进 claude 的 stdin）。
	require.NoError(t, k.DB.Where("id = ?", requestID).First(&row).Error)
	assert.Equal(t, model.RequestStatusApproved, row.Status)
	assert.Equal(t, model.ResponseStatusSent, row.ResponseStatus)
}

// web 拒绝（deny + interrupt）：决策帧 deny 带附言与 interrupt 标记
// （deny_interrupt：代理补发 interrupt 控制帧打断当前轮）。
func TestAgentPermission_DenyInterruptFlow(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, tokenID, userID := newAgentUser(t, k, "perm-deny@example.com")
	rowID := "row-perm-deny"
	seedAgentTokenSession(t, k, userID, rowID, "claude-perm-deny", tokenID)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, agentFrame{Type: "permission.request", Seq: 1,
		SessionRowID: rowID, ClaudeSessionID: "claude-perm-deny",
		ToolUseID: "call_deny_1", ToolName: "Bash",
		ToolInput: json.RawMessage(`{"command":"git push --force"}`),
	})
	requestID := pendingPermissionID(t, k, access, rowID)

	st, env := k.DoJSON("POST", "/api/v1/requests/"+requestID+"/decision", access,
		map[string]any{"type": "deny", "message": "太危险了", "interrupt": true})
	require.Equal(t, 200, st)
	require.True(t, env.Success)

	f := readDecision(t, ws)
	assert.Equal(t, "call_deny_1", f.ToolUseID)
	assert.Equal(t, "deny", f.Decision)
	assert.Equal(t, "太危险了", f.Message)
	assert.True(t, f.Interrupt, "deny_interrupt 必须带 interrupt 标记")
	assert.Empty(t, f.UpdatedInput)
}

// 超时（spec 3.7）：等待窗口到点自动拒绝——deny 回执必达（附言“审批超时”）、
// 行记 denied_timeout（via system）、Claude 继续本轮：会话行不停止。
func TestAgentPermission_TimeoutDeniesWithReceipt(t *testing.T) {
	k := testkit.New(t)
	_, plain, _, tokenID, userID := newAgentUser(t, k, "perm-timeout@example.com")
	rowID := "row-perm-timeout"
	seedAgentTokenSession(t, k, userID, rowID, "claude-perm-timeout", tokenID)
	// 打开超时拒绝（wait_seconds 按部署默认 300；假时钟推进即到点）：
	// 行走 denied_timeout 路径。deny_on_timeout 关闭时行会记 expired——
	// 回执同样是 deny（fillDecision 的恒拒映射，单测覆盖）。
	require.NoError(t, k.DB.Model(&model.UserSettings{}).
		Where("user_id = ?", userID).
		Update("deny_on_timeout", true).Error)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, agentFrame{Type: "permission.request", Seq: 1,
		SessionRowID: rowID, ClaudeSessionID: "claude-perm-timeout",
		ToolUseID: "call_timeout_1", ToolName: "Bash",
		ToolInput: json.RawMessage(`{"command":"sleep 8"}`),
	})
	var requestID string
	require.Eventually(t, func() bool {
		var row model.Request
		err := k.DB.Where("claude_session_id = ? AND status = ?", rowID, model.RequestStatusPending).
			First(&row).Error
		if err != nil {
			return false
		}
		requestID = row.ID
		return true
	}, 3*time.Second, 20*time.Millisecond, "权限请求必须落成 pending 请求行")

	// 回执读在时钟推进之前挂起：web 关着也没人审批，等到点自动拒绝。
	// WHY 读预算 10 秒（远大于单测内的到达时间）：读的 ctx 过期会把
	// 尚未到达的帧一起丢掉；满载套件（-race、两包并行、SQLite 写排队）
	// 里桥接链路可能超过短预算，误报“回执没发”。
	got := make(chan agentFrame, 1)
	go func() {
		f, err := readCommandFrameWithin(t, ws, 10*time.Second)
		if err == nil {
			got <- f
		}
	}()

	// 推过等待窗口（部署默认 300 秒，testkit 固定配置）：假时钟到点即触发。
	k.Clock.Advance(301 * time.Second)

	select {
	case f := <-got:
		assert.Equal(t, "permission.decision", f.Type)
		assert.Equal(t, "call_timeout_1", f.ToolUseID)
		assert.Equal(t, "deny", f.Decision, "远程权限超时恒为拒绝（协议必须回执）")
		assert.Equal(t, "审批超时", f.Message, "未配置 deny_message 时附“审批超时”")
		assert.False(t, f.Interrupt, "超时拒绝仅拒绝该次工具调用，不打断")
	case <-time.After(12 * time.Second):
		t.Fatal("超时路径没有把 deny 回执发给代理")
	}

	var row model.Request
	require.NoError(t, k.DB.Where("id = ?", requestID).First(&row).Error)
	assert.Equal(t, model.RequestStatusDeniedTimeout, row.Status)
	assert.Equal(t, model.DecisionViaSystem, row.DecisionVia)

	// Claude 继续本轮：会话行保持 running，没有被超时停止。
	var sess model.ClaudeSession
	require.NoError(t, k.DB.Where("id = ?", rowID).First(&sess).Error)
	assert.Equal(t, model.ClaudeSessionStateRunning, sess.State)
	assert.Nil(t, sess.EndedAt, "会话不应被超时拒绝停止")
}

// 断联兜底：代理 WS 断开时未决的权限请求不提前拒绝（等待窗口照跑）；
// 决策就绪时代理离线 → 回执进离线队列，重连登记后补投。
func TestAgentPermission_DisconnectThenReconnectReceivesDecision(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, tokenID, userID := newAgentUser(t, k, "perm-reconnect@example.com")
	rowID := "row-perm-reconnect"
	seedAgentTokenSession(t, k, userID, rowID, "claude-perm-reconnect", tokenID)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, agentFrame{Type: "permission.request", Seq: 1,
		SessionRowID: rowID, ClaudeSessionID: "claude-perm-reconnect",
		ToolUseID: "call_re_1", ToolName: "Bash",
		ToolInput: json.RawMessage(`{"command":"npm test"}`),
	})
	requestID := pendingPermissionID(t, k, access, rowID)

	// 断联：断联本身不拒绝（行仍 pending），也不立刻回执。
	_ = ws.Close(websocket.StatusNormalClosure, "agent quit")
	require.Eventually(t, func() bool { return !k.Agents.Online(tokenID) }, 3*time.Second, 20*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	var row model.Request
	require.NoError(t, k.DB.Where("id = ?", requestID).First(&row).Error)
	assert.Equal(t, model.RequestStatusPending, row.Status, "断联不提前拒绝（等待窗口照跑）")

	// 决策在代理离线期间落库：回执进离线队列。
	st, env := k.DoJSON("POST", "/api/v1/requests/"+requestID+"/decision", access,
		map[string]any{"type": "allow"})
	require.Equal(t, 200, st)
	require.True(t, env.Success)
	time.Sleep(100 * time.Millisecond)

	// 重连：决策回执经离线队列补投——claude 的 control_response 不挂死。
	ws2 := dialAgentWS(t, k)
	authenticate(t, ws2, plain)
	f := readDecision(t, ws2)
	assert.Equal(t, "call_re_1", f.ToolUseID)
	assert.Equal(t, "allow", f.Decision)
	assert.JSONEq(t, `{"command":"npm test"}`, string(f.UpdatedInput))
}

// 服务器不下发 bypassPermissions（spec 3 决策 7）：session.start 下发帧的
// 线上 JSON 没有任何权限模式与危险开关字段——协议层就不存在这个通道。
func TestAgentSessionStart_FrameCarriesNoPermissionMode(t *testing.T) {
	k := testkit.New(t)
	_, plain, _, tokenID, userID := newAgentUser(t, k, "perm-startframe@example.com")
	rowID := "row-start-frame"
	seedAgentTokenSession(t, k, userID, rowID, "claude-start-frame", tokenID)

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)

	require.True(t, k.Agents.Send(tokenID, agentserver.Frame{
		Type:            agentserver.FrameSessionStart,
		ClaudeSessionID: "claude-start-frame",
		SessionRowID:    rowID,
		Cwd:             `C:/work/demo`,
		Text:            "第一条",
	}))
	f, err := readCommandFrame(t, ws)
	require.NoError(t, err)
	require.Equal(t, "session.start", f.Type)
	lower := strings.ToLower(frameJSON(t, f))
	assert.NotContains(t, lower, "bypass")
	assert.NotContains(t, lower, "permission")
	assert.NotContains(t, lower, "dangerously")
}

// frameJSON 把黑盒帧视图序列化成线上 JSON（同 wsjson 的编码形态）。
func frameJSON(t *testing.T, f agentFrame) string {
	t.Helper()
	raw, err := json.Marshal(f)
	require.NoError(t, err)
	return string(raw)
}
