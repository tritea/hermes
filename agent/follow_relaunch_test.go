// 守卫 (B) 的上下文已旧重启用例（票 64 方案 D，§0 第 8/15 条）：进程存活
// 期间检出本机窗口写入 → 下一条 idle 消息先过守卫再按票 58 的原地重启把
// 这条消息作为首条输入写出（模型与推理强度沿用当前取值）；60 秒内有本机窗
// 口行时拒绝（回 session_active_locally）；重启失败沿用票 58 的收尾，审计
// follow.relaunch。
package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// staleTestManager 构造带监视、参数日志与审计的会话管理器。
func staleTestManager(t *testing.T, mutate func(*SessionConfig)) (*SessionManager, *fakeUpstream, string, string) {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "args.log")
	t.Setenv("FAKE_CLAUDE_ARGS_LOG", logPath)
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	audit, err := OpenAuditLog(auditPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = audit.Close() })
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Audit = audit
		c.Security.TranscriptWatchInterval = watchInterval
		c.Models = ModelsConfig{}
		if mutate != nil {
			mutate(c)
		}
	})
	return m, up, logPath, auditPath
}

// staleAuditEntries 读审计里的 follow.relaunch 条目。
func staleAuditEntries(t *testing.T, path string) []AuditEntry {
	t.Helper()
	var out []AuditEntry
	for _, e := range readAuditEntries(t, path) {
		if e.Action == "follow.relaunch" {
			out = append(out, e)
		}
	}
	return out
}

// seedStaleForeign 等会话空闲后向 transcript 追加一行外部写入（ageAgo 是
// 行 timestamp 距现在多久——守卫的“60 秒窗口”按它判定），等监视器把它上
// 传（staleContext 置位）。
func seedStaleForeign(t *testing.T, m *SessionManager, up *fakeUpstream, folder, rowID, sid, uuid, text string, ageAgo time.Duration) {
	t.Helper()
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)
	before := len(foreignUploads(up.snapshot()))
	ts := time.Now().UTC().Add(-ageAgo).Format(time.RFC3339)
	appendLines(t, m, folder, sid,
		userLine(sid, uuid, ts, text))
	require.Eventually(t, func() bool {
		return len(foreignUploads(up.snapshot())) > before
	}, 5*time.Second, 10*time.Millisecond, "本机窗口写入应被监视器上传")
	m.mu.Lock()
	stale := m.follow[rowID] != nil && m.follow[rowID].staleContext
	m.mu.Unlock()
	require.True(t, stale, "前置：条目应标“上下文已旧”")
}

// TestStaleContextRelaunchesOnNextIdleSend 下一条 idle 消息触发原地重启：
// 模型与推理强度沿用当前取值（不回落默认）、审计 follow.relaunch（
// reason=stale_context）、触发消息作为重启后进程的首条输入、行不收敛成已
// 结束。
func TestStaleContextRelaunchesOnNextIdleSend(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", "uuid-stale")
	m, up, logPath, auditPath := staleTestManager(t, nil)
	folder := startOf(m)
	startModelSession(m, "row-stale-r", watchSID, "第一轮", "sonnet", "high")
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)
	seedStaleForeign(t, m, up, folder, "row-stale-r", watchSID, "stale-f1", "电脑上写的一轮", 61*time.Second)

	sendMessageFrame(m, "row-stale-r", "重启后的消息")
	awaitIdleCount(t, up, 2)

	lines := readArgsLines(t, logPath)
	require.Len(t, lines, 2, "应有一次原地重启")
	assert.Contains(t, lines[1], "--resume watch-sid")
	assert.Contains(t, lines[1], "--model sonnet", "纯 stale 重启沿用当前模型")
	assert.Contains(t, lines[1], "--effort high", "纯 stale 重启沿用当前推理强度")
	assert.NotContains(t, lines[1], "--session-id", "重启续用同一会话键")

	frames := up.snapshot()
	assert.Contains(t, uploadedTextsOfRow(frames, "row-stale-r"), "重启后的消息", "触发消息是重启后进程的首条输入")
	assert.NotContains(t, stateFrames(frames), agentserver.SessionStateExited, "重启不是对话结束")

	entries := staleAuditEntries(t, auditPath)
	require.Len(t, entries, 1)
	assert.Equal(t, "row-stale-r", entries[0].SessionRowID)
	assert.Equal(t, relaunchReasonStale, entries[0].Reason)

	// 消费：重启成功后标记清除。
	m.mu.Lock()
	stale := m.follow["row-stale-r"].staleContext
	m.mu.Unlock()
	assert.False(t, stale, "重启成功后 staleContext 清除")
}

// TestStaleRelaunchBlockedWhileLocalWindowActive 60 秒内有本机窗口行时拒绝：
// 回 session_active_locally（received=message.send，带行 ID 与原因文案），
// 不重启、不起新进程。
func TestStaleRelaunchBlockedWhileLocalWindowActive(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", "uuid-stale")
	m, up, logPath, _ := staleTestManager(t, nil)
	folder := startOf(m)
	startModelSession(m, "row-stale-b", watchSID, "第一轮", "sonnet", "")
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)
	seedStaleForeign(t, m, up, folder, "row-stale-b", watchSID, "stale-b1", "刚写的外部行", 10*time.Second)

	sendMessageFrame(m, "row-stale-b", "这条要被拒")
	frame := awaitErrorCode(t, up, agentserver.AgentRejectSessionActiveLocally)
	assert.Equal(t, "row-stale-b", frame.SessionRowID)
	assert.Equal(t, agentserver.FrameMessageSend, frame.Received)
	assert.NotEmpty(t, frame.Message, "错误帧带原因文案")

	assert.Len(t, readArgsLines(t, logPath), 1, "拒绝不得触发重启")
	m.mu.Lock()
	stale := m.follow["row-stale-b"].staleContext
	m.mu.Unlock()
	assert.True(t, stale, "标记保留到下一次 idle 发送")
}

// TestStaleRelaunchFailureFollowsTicket58 stale 重启 spawn 失败：回
// spawn_failed（received=message.send）、走原正常收尾（删会话、上报
// exited）、审计 follow.relaunch（reason=spawn_failed）。
func TestStaleRelaunchFailureFollowsTicket58(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", "uuid-stale")
	m, up, logPath, auditPath := staleTestManager(t, nil)
	folder := startOf(m)
	startModelSession(m, "row-stale-f", watchSID, "第一轮", "sonnet", "")
	waitForState(t, up, agentserver.SessionStateIdle, 10*time.Second)
	seedStaleForeign(t, m, up, folder, "row-stale-f", watchSID, "stale-f2", "外部写入", 61*time.Second)

	// 测试缝：把可执行文件换成不存在的路径（重启 spawn 必失败）。
	m.cfg.ClaudePath = filepath.Join(t.TempDir(), "missing-claude")
	sendMessageFrame(m, "row-stale-f", "触发重启")

	frame := awaitErrorCode(t, up, agentserver.AgentRejectSpawnFailed)
	assert.Equal(t, "row-stale-f", frame.SessionRowID)
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateExited {
				return true
			}
		}
		return false
	}, 3*time.Second, 10*time.Millisecond, "失败后走原收尾（exited）")
	assert.Len(t, readArgsLines(t, logPath), 1, "失败的一次没有 spawn 成功")

	entries := staleAuditEntries(t, auditPath)
	require.Len(t, entries, 1)
	assert.Equal(t, relaunchReasonSpawnFailed, entries[0].Reason)
}
