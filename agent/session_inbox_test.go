// 插话收件箱投递的用例（票 69）：桩连接器记录两行（auth 在前、user 行正文
// 等于帧正文）；delivered_via=inbox 回执与审计；各退回原因各自命中；审计
// 与日志不含桩的错误原文；入口门拒绝时桩零调用。全部经注入的临时目录。
package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// stubInboxDialer 是内存连接器桩：记录写进的行；err 非空时拨号失败。
type stubInboxDialer struct {
	mu    sync.Mutex
	lines []string
	err   error
	dials atomic.Int32
}

func (d *stubInboxDialer) DialInbox(addr string) (inboxConn, error) {
	d.dials.Add(1)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return nil, d.err
	}
	return &stubInboxConn{d: d}, nil
}

// linesSnapshot 取已记录的行副本。
func (d *stubInboxDialer) linesSnapshot() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.lines...)
}

// stubInboxConn 是桩连接：Write 记行，Close 空操作。
type stubInboxConn struct{ d *stubInboxDialer }

func (c *stubInboxConn) Write(p []byte) (int, error) {
	c.d.mu.Lock()
	defer c.d.mu.Unlock()
	c.d.lines = append(c.d.lines, string(p))
	return len(p), nil
}

func (c *stubInboxConn) Close() error { return nil }

// newInboxTestManager 构造带收件箱目录、桩连接器、白名单目录与审计文件的
// 会话管理器；返回管理器、上游、收件箱目录、桩与审计文件路径。
func newInboxTestManager(t *testing.T, mutate func(*SessionConfig)) (*SessionManager, *fakeUpstream, string, *stubInboxDialer, string) {
	t.Helper()
	inboxDir := t.TempDir()
	folders := t.TempDir()
	stub := &stubInboxDialer{}
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	audit, err := OpenAuditLog(auditPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = audit.Close() })
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Folders = []string{folders}
		c.InboxDir = inboxDir
		c.DialInbox = stub
		c.Audit = audit
		if mutate != nil {
			mutate(c)
		}
	})
	return m, up, inboxDir, stub, auditPath
}

// inboxTestSocket 与 inboxTestToken 是投递用例的占位值（无真实凭据）。
const (
	inboxTestSocket = `\\.\pipe\LOCAL\cc-msg-test-placeholder`
	inboxTestToken  = "cc-msg-test-placeholder-token"
)

// seedInboxEntry 写一条收件箱条目（cwd 由调用方给白名单内目录）。
func seedInboxEntry(t *testing.T, inboxDir, sessionID, cwd string) inboxEntry {
	t.Helper()
	entry := inboxEntry{
		Socket: inboxTestSocket,
		Token:  inboxTestToken,
		Cwd:    cwd,
		SeenAt: time.Now().UTC().Format(time.RFC3339),
	}
	require.NoError(t, writeInboxEntry(inboxDir, sessionID, entry))
	return entry
}

// inboxTestManager 返回管理器白名单目录（newInboxTestManager 里生成的目录
// 没有直接暴露——从 cfg 取）。
func inboxTestFolder(m *SessionManager) string { return m.cfg.Folders[0] }

// TestHandleInterject_DeliversToInbox 有条目且白名单内、无存活进程 → 桩收
// 到两行：第一行 auth（令牌取条目）、第二行 user 的 content 等于帧正文；
// 回执 delivered_via=inbox；审计 instruction.deliver Decision=inbox。
func TestHandleInterject_DeliversToInbox(t *testing.T) {
	m, up, inboxDir, stub, auditPath := newInboxTestManager(t, nil)
	cwd := inboxTestFolder(m)
	seedInboxEntry(t, inboxDir, "sid-69x", cwd)

	m.HandleCommand(agentserver.Frame{
		Type:            agentserver.FrameInstructionInterject,
		RequestID:       "req-inbox",
		SessionRowID:    "row-69",
		ClaudeSessionID: "sid-69x",
		Text:            "留给电脑上的一句话",
		ClientIP:        "203.0.113.9",
	})

	res := awaitInterjectResult(t, up, "req-inbox")
	assert.Equal(t, "inbox", res.DeliveredVia)
	assert.Empty(t, res.FallbackReason)
	assert.Equal(t, "row-69", res.SessionRowID)

	lines := stub.linesSnapshot()
	require.Len(t, lines, 2, "两行配方")
	var auth struct {
		Type  string `json:"type"`
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &auth))
	assert.Equal(t, "auth", auth.Type)
	assert.Equal(t, inboxTestToken, auth.Token, "auth 行在前且令牌取自条目")
	var user struct {
		Type    string `json:"type"`
		Message struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"message"`
	}
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &user))
	assert.Equal(t, "user", user.Type)
	assert.Equal(t, "user", user.Message.Role)
	assert.Equal(t, "留给电脑上的一句话", user.Message.Content, "正文等于帧正文（纯文本）")

	entries := readAuditLog(t, auditPath)
	require.Len(t, entries, 2, "入口门一条 + 投递一条")
	assert.Equal(t, interjectAuditAction, entries[1].Action)
	assert.Equal(t, "inbox", entries[1].Decision)
	assert.Empty(t, entries[1].Reason)
	assert.Equal(t, "row-69", entries[1].SessionRowID)
	assert.Equal(t, "203.0.113.9", entries[1].ClientIP)
	raw, err := os.ReadFile(auditPath)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), inboxTestSocket, "地址不进审计")
	assert.NotContains(t, string(raw), inboxTestToken, "令牌不进审计")
	assert.NotContains(t, string(raw), "留给电脑上的一句话", "正文不进审计")
}

// TestHandleInterject_FallsBack 各退回原因：没有条目 → no_inbox（同步回执、
// 桩零调用）；本代理有同会话键的存活进程 → owned；条目 cwd 在白名单外 →
// folder；hook_only → hook_only；没有会话键 → no_inbox。
func TestHandleInterject_FallsBack(t *testing.T) {
	t.Run("no_inbox", func(t *testing.T) {
		m, up, _, stub, _ := newInboxTestManager(t, nil)
		m.HandleCommand(agentserver.Frame{
			Type:            agentserver.FrameInstructionInterject,
			RequestID:       "req-noentry",
			SessionRowID:    "row-n1",
			ClaudeSessionID: "sid-none",
			Text:            "hello",
		})
		res := awaitInterjectResult(t, up, "req-noentry")
		assert.Empty(t, res.DeliveredVia)
		assert.Equal(t, "no_inbox", res.FallbackReason)
		assert.Zero(t, stub.dials.Load(), "没有条目不拨号")
	})

	t.Run("owned", func(t *testing.T) {
		m, up, inboxDir, stub, _ := newInboxTestManager(t, nil)
		seedInboxEntry(t, inboxDir, "sid-live", inboxTestFolder(m))
		// 同会话键的存活进程（非 exited）。
		m.mu.Lock()
		m.sessions["row-live"] = &managedSession{rowID: "row-live", claudeSID: "sid-live", state: stateRunning}
		m.mu.Unlock()
		m.HandleCommand(agentserver.Frame{
			Type:            agentserver.FrameInstructionInterject,
			RequestID:       "req-owned",
			SessionRowID:    "row-owned",
			ClaudeSessionID: "sid-live",
			Text:            "hello",
		})
		res := awaitInterjectResult(t, up, "req-owned")
		assert.Equal(t, "owned", res.FallbackReason)
		assert.Zero(t, stub.dials.Load(), "有存活进程不投递")
	})

	t.Run("folder", func(t *testing.T) {
		m, up, inboxDir, stub, _ := newInboxTestManager(t, nil)
		seedInboxEntry(t, inboxDir, "sid-out", t.TempDir()) // 白名单外
		m.HandleCommand(agentserver.Frame{
			Type:            agentserver.FrameInstructionInterject,
			RequestID:       "req-folder",
			SessionRowID:    "row-folder",
			ClaudeSessionID: "sid-out",
			Text:            "hello",
		})
		res := awaitInterjectResult(t, up, "req-folder")
		assert.Equal(t, "folder", res.FallbackReason)
		assert.Zero(t, stub.dials.Load())
	})

	t.Run("hook_only", func(t *testing.T) {
		m, up, inboxDir, stub, _ := newInboxTestManager(t, nil)
		seedInboxEntry(t, inboxDir, "sid-hold", inboxTestFolder(m))
		m.HandleCommand(agentserver.Frame{
			Type:            agentserver.FrameInstructionInterject,
			RequestID:       "req-hookonly",
			SessionRowID:    "row-hookonly",
			ClaudeSessionID: "sid-hold",
			Text:            "hello",
			HookOnly:        true,
		})
		res := awaitInterjectResult(t, up, "req-hookonly")
		assert.Empty(t, res.DeliveredVia)
		assert.Equal(t, "hook_only", res.FallbackReason)
		assert.Zero(t, stub.dials.Load())
	})

	t.Run("无会话键", func(t *testing.T) {
		m, up, _, stub, _ := newInboxTestManager(t, nil)
		m.HandleCommand(agentserver.Frame{
			Type:         agentserver.FrameInstructionInterject,
			RequestID:    "req-nosid",
			SessionRowID: "row-nosid",
			Text:         "hello",
		})
		res := awaitInterjectResult(t, up, "req-nosid")
		assert.Equal(t, "no_inbox", res.FallbackReason)
		assert.Zero(t, stub.dials.Load())
	})
}

// TestHandleInterject_ConnectFailureFallback 连接失败 → connect_failed；审
// 记 Decision=hook；审计与日志不含桩错误原文（原文里有意埋了地址样式的串）。
func TestHandleInterject_ConnectFailureFallback(t *testing.T) {
	m, up, inboxDir, stub, auditPath := newInboxTestManager(t, nil)
	cwd := inboxTestFolder(m)
	seedInboxEntry(t, inboxDir, "sid-dead", cwd)
	stub.err = os.ErrPermission // 桩错误（不含地址也不含令牌；用例另验审计不含原文）

	m.HandleCommand(agentserver.Frame{
		Type:            agentserver.FrameInstructionInterject,
		RequestID:       "req-dead",
		SessionRowID:    "row-dead",
		ClaudeSessionID: "sid-dead",
		Text:            "hello",
	})
	res := awaitInterjectResult(t, up, "req-dead")
	assert.Empty(t, res.DeliveredVia)
	assert.Equal(t, "connect_failed", res.FallbackReason)

	entries := readAuditLog(t, auditPath)
	require.Len(t, entries, 2)
	assert.Equal(t, interjectAuditAction, entries[1].Action)
	assert.Equal(t, "hook", entries[1].Decision, "退回报 Decision=hook")
	assert.Equal(t, "connect_failed", entries[1].Reason)

	raw, err := os.ReadFile(auditPath)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "permission denied", "桩错误原文不进审计")
	assert.NotContains(t, string(raw), inboxTestSocket)
}

// TestHandleInterject_NeverDeliversWithoutGate 入口门拒绝（mode=off）→ 错
// 误帧、无回执、桩零调用——投递只在过门之后发生。
func TestHandleInterject_NeverDeliversWithoutGate(t *testing.T) {
	m, up, inboxDir, stub, _ := newInboxTestManager(t, func(c *SessionConfig) {
		c.Security.Mode = SecurityModeOff
	})
	seedInboxEntry(t, inboxDir, "sid-gate", inboxTestFolder(m))
	m.HandleCommand(agentserver.Frame{
		Type:            agentserver.FrameInstructionInterject,
		RequestID:       "req-gate",
		SessionRowID:    "row-gate",
		ClaudeSessionID: "sid-gate",
		Text:            "hello",
	})
	err := awaitErrorCode(t, up, "mode_off")
	assert.Equal(t, agentserver.FrameInstructionInterject, err.Received)
	assert.Zero(t, stub.dials.Load(), "没过门不投递")
}

// connStubDialer 返回固定连接的桩连接器。
type connStubDialer struct{ conn inboxConn }

func (d *connStubDialer) DialInbox(string) (inboxConn, error) { return d.conn, nil }

// blockingInboxConn 模拟"对端不读"：Write 永远阻塞，直到 Close 解除（票 69
// 审查修复 3 的红用例：修复前 deliverToInbox 会无限挂死）。
type blockingInboxConn struct {
	release chan struct{}
	once    sync.Once
}

func (c *blockingInboxConn) Write(p []byte) (int, error) {
	<-c.release
	return 0, errors.New("connection closed by watchdog")
}

func (c *blockingInboxConn) Close() error {
	c.once.Do(func() { close(c.release) })
	return nil
}

// TestDeliverToInbox_WriteBlockedTimesOut 整个投递尝试有看门狗封顶（计划承
// 诺"约 3 秒"）：对端不读时 Write 无限阻塞，到点看门狗强制关连接，该次投
// 递按 timeout 收敛（服务器 15 秒前就拿到回执，不等 504）。
func TestDeliverToInbox_WriteBlockedTimesOut(t *testing.T) {
	prev := inboxTotalBudget
	inboxTotalBudget = 150 * time.Millisecond
	t.Cleanup(func() { inboxTotalBudget = prev })

	stub := &connStubDialer{conn: &blockingInboxConn{release: make(chan struct{})}}
	err := deliverToInbox(stub, inboxEntry{Socket: inboxTestSocket, Token: inboxTestToken}, "hi")
	require.ErrorIs(t, err, errInboxTimedOut, "被看门狗打断的写按 timeout 收敛")
	assert.Equal(t, "timeout", fallbackReasonOf(err))
}
