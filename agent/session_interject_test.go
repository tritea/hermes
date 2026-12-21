// 插话的代理侧用例（票 67，ADR-0018，BDD）：instruction.interject 与
// message.send 走同一道入口门（mode=off、急停、每小时限额、require_signed=all
// 验签、nonce 重放），过门后只回 instruction.result——不起进程、不找会话、
// 不占并发名额、正文不落地；拒绝走既有 error 帧（received 带帧型与行 ID）。
package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// newInterjectManager 构造带审计文件的会话管理器（门禁档位由 mutate 定）。
func newInterjectManager(t *testing.T, mutate func(*SessionConfig)) (*SessionManager, *fakeUpstream, string) {
	t.Helper()
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	audit, err := OpenAuditLog(auditPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = audit.Close() })
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Audit = audit
		// 票 69：收件箱索引目录也钉在临时目录——既有用例的帧带会话键，不
		// 读真实 HOME 下的 ~/.hermes-agent/inbox（那里没有条目，行为不变）。
		c.InboxDir = t.TempDir()
		if mutate != nil {
			mutate(c)
		}
	})
	return m, up, auditPath
}

// newInterjectSignedManager 构造签名门禁全开（require_signed=all）且带审计
// 文件的会话管理器（照 signing_test.go 的 newSignedManager，加审计缝与已配
// 对设备）：返回管理器、上游、客户端签名器、代理身份与审计路径。
func newInterjectSignedManager(t *testing.T) (*SessionManager, *fakeUpstream, *clientSigner, *Identity, string) {
	t.Helper()
	dir := t.TempDir()
	auditPath := filepath.Join(dir, "audit.jsonl")
	audit, err := OpenAuditLog(auditPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = audit.Close() })
	proxy := newTestIdentity(t)
	client := &clientSigner{id: newTestIdentity(t), deviceID: "dev-interject"}
	store := NewDeviceStore(filepath.Join(dir, "paired_devices.json"))
	require.NoError(t, store.Add(PairedDevice{
		DeviceID: client.deviceID, Name: "测试设备", PubKey: client.id.PublicKeyBase64(),
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}))
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Identity = proxy
		c.Devices = store
		c.Security.RequireSigned = SecuritySignAll
		c.Audit = audit
	})
	return m, up, client, proxy, auditPath
}

// awaitInterjectResult 等一帧 instruction.result（按 request_id）。
func awaitInterjectResult(t *testing.T, up *fakeUpstream, requestID string) agentserver.Frame {
	t.Helper()
	var got agentserver.Frame
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameInstructionResult && f.RequestID == requestID {
				got = f
				return true
			}
		}
		return false
	}, 3*time.Second, 10*time.Millisecond, "应收到 instruction.result")
	return got
}

// hasErrorFrameOf 报告快照里有没有指定帧型+错误码的 error 帧。
func hasErrorFrameOf(frames []agentserver.Frame, received, code string) bool {
	for _, f := range frames {
		if f.Type == agentserver.FrameError && f.Error == code && f.Received == received {
			return true
		}
	}
	return false
}

// interjectFrame 构造一条服务器发来的插话帧。
func interjectFrame(requestID, rowID string) agentserver.Frame {
	return agentserver.Frame{
		Type:            agentserver.FrameInstructionInterject,
		RequestID:       requestID,
		SessionRowID:    rowID,
		ClaudeSessionID: "sid-67",
		Text:            "留给电脑上的一句话",
		ClientIP:        "203.0.113.9",
	}
}

// TestHandleInterject_RepliesResultAndAudits require_signed=off：过门后回
// instruction.result（request_id 与 session_row_id 带回、正文不回带），落一条
// instruction.interject 审计（行 ID 与来源 IP），不起进程、不占并发名额、
// 正文不进审计。
func TestHandleInterject_RepliesResultAndAudits(t *testing.T) {
	m, up, auditPath := newInterjectManager(t, nil) // 测试基线：RequireSigned=off

	m.HandleCommand(interjectFrame("req-67", "row-67"))

	res := awaitInterjectResult(t, up, "req-67")
	assert.Equal(t, "row-67", res.SessionRowID, "回执按本机行 ID 带回")
	assert.Empty(t, res.Text, "正文不回带")
	assert.Zero(t, m.Count(), "不起进程、不占并发名额")

	entries := readAuditLog(t, auditPath)
	require.Len(t, entries, 1, "入口门通过落一条审计")
	assert.Equal(t, "instruction.interject", entries[0].Action)
	assert.Equal(t, "row-67", entries[0].SessionRowID)
	assert.Equal(t, "203.0.113.9", entries[0].ClientIP)
	assert.Empty(t, entries[0].Reason, "通过不带拒绝原因")
	raw, err := os.ReadFile(auditPath)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "留给电脑上的一句话", "正文不进审计")
}

// TestHandleInterject_GateApplies 入口门与 message.send 同一道（ADR-0018）：
// mode=off 回 mode_off 且无回执；require_signed=all 无 auth 回
// invalid_signature；合法签名放行并回执；同 nonce 重放被拒；急停激活回
// agent_paused。
func TestHandleInterject_GateApplies(t *testing.T) {
	t.Run("mode_off", func(t *testing.T) {
		m, up, _ := newInterjectManager(t, func(c *SessionConfig) {
			c.Security.Mode = SecurityModeOff
		})
		m.HandleCommand(interjectFrame("req-off", "row-off"))
		err := awaitErrorCode(t, up, "mode_off")
		assert.Equal(t, agentserver.FrameInstructionInterject, err.Received)
		assert.Equal(t, "row-off", err.SessionRowID, "拒绝帧带行 ID（服务器路由用）")
		assert.Zero(t, m.Count())
		for _, f := range up.snapshot() {
			assert.NotEqual(t, agentserver.FrameInstructionResult, f.Type, "拒绝无回执")
		}
	})

	t.Run("missing auth", func(t *testing.T) {
		m, up, _, _, _ := newInterjectSignedManager(t)
		m.HandleCommand(interjectFrame("req-noauth", "row-noauth"))
		err := awaitErrorCode(t, up, ErrInvalidSignature)
		assert.Equal(t, agentserver.FrameInstructionInterject, err.Received)
	})

	t.Run("valid signature", func(t *testing.T) {
		m, up, client, proxy, _ := newInterjectSignedManager(t)
		frame := interjectFrame("req-sig", "row-sig")
		ts := m.cfg.Now().Unix()
		frame.Auth = &[]agentserver.CommandAuth{
			client.signCommand(t, proxy.Fingerprint(), SignActionInterject, ts, "nonce-67-sig", commandPayloadOf(frame)),
		}[0]
		m.HandleCommand(frame)
		res := awaitInterjectResult(t, up, "req-sig")
		assert.Equal(t, "row-sig", res.SessionRowID)
	})

	t.Run("replayed nonce", func(t *testing.T) {
		m, up, client, proxy, _ := newInterjectSignedManager(t)
		frame := interjectFrame("req-rp1", "row-rp1")
		ts := m.cfg.Now().Unix()
		frame.Auth = &[]agentserver.CommandAuth{
			client.signCommand(t, proxy.Fingerprint(), SignActionInterject, ts, "nonce-67-dup", commandPayloadOf(frame)),
		}[0]
		m.HandleCommand(frame)
		awaitInterjectResult(t, up, "req-rp1")

		// 同一 nonce 再发一条：滑动窗口内重放必拒（不同行也不行）。
		replay := interjectFrame("req-rp2", "row-rp2")
		replay.Auth = &[]agentserver.CommandAuth{
			client.signCommand(t, proxy.Fingerprint(), SignActionInterject, ts, "nonce-67-dup", commandPayloadOf(replay)),
		}[0]
		m.HandleCommand(replay)
		err := awaitErrorCode(t, up, ErrInvalidSignature)
		assert.Equal(t, agentserver.FrameInstructionInterject, err.Received)
	})

	t.Run("pause sentinel", func(t *testing.T) {
		pauseFile := filepath.Join(t.TempDir(), "paused")
		m, up, _ := newInterjectManager(t, func(c *SessionConfig) {
			c.Security.PauseFile = pauseFile
		})
		require.NoError(t, CreatePauseFile(pauseFile))
		require.True(t, m.PauseCheck(), "哨兵存在即急停")
		m.HandleCommand(interjectFrame("req-paused", "row-paused"))
		err := awaitErrorCode(t, up, "agent_paused")
		assert.Equal(t, agentserver.FrameInstructionInterject, err.Received)
	})
}

// TestHandleInterject_NeverTouchesSessions 代理对插话的全部责任是这道门：
// 会话表为空、帧的行 ID 不在本地会话表里，都照常回执——不回
// unknown_session、不产生任何状态帧、不找跟随条目。
func TestHandleInterject_NeverTouchesSessions(t *testing.T) {
	m, up, _ := newInterjectManager(t, nil)
	require.Zero(t, m.Count(), "前置：没有任何托管会话")

	m.HandleCommand(interjectFrame("req-ghost", "row-ghost"))

	res := awaitInterjectResult(t, up, "req-ghost")
	assert.Equal(t, "row-ghost", res.SessionRowID, "未知行 ID 照常回执")
	for _, f := range up.snapshot() {
		assert.NotEqual(t, agentserver.FrameError, f.Type, "不回 unknown_session")
		assert.NotEqual(t, agentserver.FrameSessionState, f.Type, "不产生状态帧")
	}
	assert.Zero(t, m.Count(), "不起进程")
}
