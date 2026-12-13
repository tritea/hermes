// “本对话内不再询问”的用例（票 28，BDD）：已放行工具的黄/绿调用由代理
// 直接放行（不转发服务器、审计 permission.auto_allowed）；红色仍转发审批；
// 验签失败的批准不写入记忆；进程退出（对话结束）后记忆自动失效。
package main

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// TestRememberStore_AddHasClear 内存集合的基本语义：按会话分隔、清空只影响
// 目标会话、nil 安全。
func TestRememberStore_AddHasClear(t *testing.T) {
	s := newRememberStore()
	assert.False(t, s.has("row-a", "Bash"))
	s.add("row-a", "Bash")
	assert.True(t, s.has("row-a", "Bash"))
	assert.False(t, s.has("row-b", "Bash"), "记忆按会话行隔离")
	assert.False(t, s.has("row-a", "Edit"), "按工具名隔离")
	s.clear("row-a")
	assert.False(t, s.has("row-a", "Bash"), "清空后不再命中")
	var nilStore *rememberStore
	nilStore.add("row-a", "Bash") // 不炸
	assert.False(t, nilStore.has("row-a", "Bash"))
	nilStore.clear("row-a")
}

// countPermissionRequests 统计快照里的 permission.request 帧数。
func countPermissionRequests(frames []agentserver.Frame) int {
	n := 0
	for _, f := range frames {
		if f.Type == agentserver.FramePermissionRequest {
			n++
		}
	}
	return n
}

// sendMessage 给已存在的会话再发一条消息（开下一轮）。
func sendMessage(m *SessionManager, rowID, text string) {
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameMessageSend, SessionRowID: rowID, Text: text,
	})
}

// allowWithRemember 是“本对话内不再询问”的决策剧本：allow 且带标记。
func allowWithRemember(frame agentserver.Frame) agentserver.Frame {
	return agentserver.Frame{
		Type:            agentserver.FramePermissionDecision,
		SessionRowID:    frame.SessionRowID,
		ClaudeSessionID: frame.ClaudeSessionID,
		ToolUseID:       frame.ToolUseID,
		Decision:        agentserver.PermissionDecisionAllow,
		UpdatedInput:    frame.ToolInput,
		RememberTool:    true,
	}
}

// 黄档：第一次 allow+remember 后，同会话同工具的下一轮调用不再转发服务器，
// 代理直接放行并审计 auto_allowed（reason=remembered）。
func TestSessionPermission_RememberedYellowAutoAllows(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Bash")
	t.Setenv("FAKE_CLAUDE_TOOL_INPUT", `{"command":"echo hi"}`)
	var mu sync.Mutex
	asks := 0
	m, up, auditFile := newSecManager(t, SecurityConfig{}, func(frame agentserver.Frame) agentserver.Frame {
		mu.Lock()
		asks++
		mu.Unlock()
		return allowWithRemember(frame)
	})
	startPermSession(t, m, "row-rem", "sid-rem", "第一轮")
	awaitIdleSnapshot(t, up)
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return asks == 1
	}, 5*time.Second, 10*time.Millisecond, "第一轮应弹一次审批")

	sendMessage(m, "row-rem", "第二轮")
	require.Eventually(t, func() bool {
		actions := readAuditActions(t, auditFile)
		return contains(actions, "permission.auto_allowed")
	}, 5*time.Second, 10*time.Millisecond, "已记忆工具的黄色调用应被代理直接放行")

	assert.Equal(t, 1, countPermissionRequests(up.snapshot()), "第二轮不应转发 permission.request")
	assert.Contains(t, readAuditActions(t, auditFile), "permission.remembered", "批准后应记录记忆动作")
}

// 红色：记忆只覆盖黄/绿——sudo 调用即使已记忆也仍然转发审批。
func TestSessionPermission_RememberedRedStillForwards(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Bash")
	t.Setenv("FAKE_CLAUDE_TOOL_INPUT", `{"command":"sudo systemctl restart demo"}`)
	m, up, auditFile := newSecManager(t, SecurityConfig{}, func(frame agentserver.Frame) agentserver.Frame {
		return allowWithRemember(frame)
	})
	startPermSession(t, m, "row-redrem", "sid-redrem", "第一轮")
	awaitIdleSnapshot(t, up)

	sendMessage(m, "row-redrem", "第二轮")
	require.Eventually(t, func() bool {
		return countPermissionRequests(up.snapshot()) >= 2
	}, 5*time.Second, 10*time.Millisecond, "红色调用即使已记忆也必须转发审批")
	assert.NotContains(t, readAuditActions(t, auditFile), "permission.auto_allowed")
}

// 验签失败：带 remember_tool 的 allow 没通过本机签名验证时，不写入记忆
// （下一轮同工具的调用仍要转发审批）。
func TestSessionPermission_RememberedRequiresVerifiedApproval(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Bash")
	t.Setenv("FAKE_CLAUDE_TOOL_INPUT", `{"command":"echo hi"}`)
	// write_and_approve 只拦批准、不拦指令；最小装配没有身份/设备，allow 恒验签失败。
	m, up, auditFile := newSecManager(t, SecurityConfig{RequireSigned: SecuritySignWriteAndApprove}, func(frame agentserver.Frame) agentserver.Frame {
		return allowWithRemember(frame)
	})
	startPermSession(t, m, "row-unverified", "sid-unverified", "第一轮")
	awaitIdleSnapshot(t, up)

	sendMessage(m, "row-unverified", "第二轮")
	require.Eventually(t, func() bool {
		return countPermissionRequests(up.snapshot()) >= 2
	}, 5*time.Second, 10*time.Millisecond, "验签失败的 remember 不得生效")
	actions := readAuditActions(t, auditFile)
	assert.NotContains(t, actions, "permission.remembered")
	assert.NotContains(t, actions, "permission.auto_allowed")
}

// 本机策略门仍然先跑：即使工具已被记忆，deny 规则命中照样直接拒绝
// （不转发服务器）。
func TestSessionPermission_RememberedStillHonorsLocalDeny(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Bash")
	t.Setenv("FAKE_CLAUDE_TOOL_INPUT", `{"command":"echo hi"}`)
	m, up, auditFile := newSecManager(t, SecurityConfig{Deny: []string{"Bash"}}, func(frame agentserver.Frame) agentserver.Frame {
		return allowWithRemember(frame)
	})
	m.remembered.add("row-deny-rem", "Bash")
	startPermSession(t, m, "row-deny-rem", "sid-deny-rem", "跑条命令")
	awaitIdleSnapshot(t, up)

	texts := uploadedTexts(up.snapshot())
	assert.Contains(t, texts, "PERM_DENIED", "deny 规则应先于记忆生效")
	assert.Equal(t, 0, countPermissionRequests(up.snapshot()), "本机拒绝不转发服务器")
	assert.Contains(t, readAuditActions(t, auditFile), "policy.denied")
	assert.NotContains(t, readAuditActions(t, auditFile), "permission.auto_allowed")
}

// 对话结束即失效：进程退出（finishSession）清空该会话的记忆。
func TestSessionPermission_RememberedClearedWhenProcessExits(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Bash")
	t.Setenv("FAKE_CLAUDE_TOOL_INPUT", `{"command":"echo hi"}`)
	m, up, _ := newSecManager(t, SecurityConfig{}, func(frame agentserver.Frame) agentserver.Frame {
		return allowWithRemember(frame)
	})
	startPermSession(t, m, "row-clear", "sid-clear", "第一轮")
	awaitIdleSnapshot(t, up)
	require.True(t, m.remembered.has("row-clear", "Bash"), "批准后应有记忆")

	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameSessionStop, SessionRowID: "row-clear"})
	require.Eventually(t, func() bool {
		return !m.remembered.has("row-clear", "Bash")
	}, 10*time.Second, 20*time.Millisecond, "进程退出后记忆应清空")
}

// contains 报告切片里是否含目标值（测试辅助）。
func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
