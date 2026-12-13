// 权限转发的本机策略门（票 23，BDD）：deny 规则、observe 只读、红色档位
// 的本机拒绝不问服务器；放行的请求帧带本机判定的 risk/risk_reasons，
// 审计按动作落本机 JSONL。
package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// newSecManager 构造带安全策略的转发管理器：decide 回放行请求的决策帧；
// 审计写进临时文件并返回其路径。
func newSecManager(
	t *testing.T,
	sec SecurityConfig,
	decide func(agentserver.Frame) agentserver.Frame,
) (*SessionManager, *scriptUpstream, string) {
	t.Helper()
	up := &scriptUpstream{decide: decide}
	audit, err := OpenAuditLog(filepath.Join(t.TempDir(), "audit.jsonl"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = audit.Close() })
	if len(sec.EnvAllow) == 0 {
		// 票 23 测试缝：空白名单放行假 claude 的行为开关（FAKE_CLAUDE_*），
		// 生产默认基线由 Resolved 兜底，这里不经过。
		sec.EnvAllow = []string{"*"}
	}
	// 票 24：既有本机策略用例显式关闭签名门禁（生产默认 all）——签名门
	// 禁的矩阵另有 signing_test/pairing_test 钉住。
	if sec.RequireSigned == "" {
		sec.RequireSigned = SecuritySignOff
	}
	cfg := SessionConfig{
		Folders:     []string{t.TempDir()},
		MaxSessions: 2,
		ClaudePath:  fakeClaudePath,
		Upstream:    up,
		Clock:       systemClock{},
		Log:         testLogger(t),
		Security:    sec,
		Audit:       audit,
	}
	m := NewSessionManager(cfg)
	up.mgr = m
	t.Cleanup(func() { m.Shutdown(2 * time.Second) })
	return m, up, audit.Path()
}

// startPermSession 在管理器白名单目录里开一个权限会话（tool_input 的路径
// 就放在该目录内——路径分级由各用例自控）。
func startPermSession(t *testing.T, m *SessionManager, rowID, sid, msg string) {
	t.Helper()
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionStart, SessionRowID: rowID,
		ClaudeSessionID: sid, Cwd: m.cfg.Folders[0], Text: msg,
	})
}

// awaitIdleSnapshot 等会话走完一轮到 idle 并返回帧快照。
func awaitIdleSnapshot(t *testing.T, up *scriptUpstream) []agentserver.Frame {
	t.Helper()
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateIdle {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "会话应走到 idle")
	return up.snapshot()
}

// assertNoPermissionRequest 断言快照里没有 permission.request 帧（本机
// 拒绝路径的“不转发服务器”）。
func assertNoPermissionRequest(t *testing.T, frames []agentserver.Frame) {
	t.Helper()
	for _, f := range frames {
		assert.NotEqual(t, agentserver.FramePermissionRequest, f.Type, "本机拒绝的请求不得转发服务器")
	}
}

// —— 本机拒绝路径（不问服务器） ——

// deny 规则命中：本机直接拒绝（附言“被本机安全策略拒绝”），不转发服务器，
// 审计记 policy.denied。
func TestSessionPermission_DenyRuleLocalDeny(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Bash")
	t.Setenv("FAKE_CLAUDE_TOOL_INPUT", `{"command":"echo hi"}`)
	m, up, auditFile := newSecManager(t, SecurityConfig{Deny: []string{"Bash"}}, func(agentserver.Frame) agentserver.Frame {
		return agentserver.Frame{}
	})
	startPermSession(t, m, "row-denyrule", "sid-denyrule", "跑条命令")
	awaitIdleSnapshot(t, up)

	texts := uploadedTexts(awaitIdleSnapshot(t, up))
	assert.Contains(t, texts, "PERM_DENIED")
	assert.Contains(t, texts, "工具出错：被本机安全策略拒绝", "本机 deny 附言进了 tool_result")
	// 票 27：本机就地拒绝在对话里留一行系统说明（文本契约只增不改）。
	assert.Contains(t, texts, "本机安全策略已拒绝：Bash（deny_rule）")
	assertNoPermissionRequest(t, up.snapshot())
	assert.Contains(t, readAuditActions(t, auditFile), "policy.denied")
}

// observe 模式：非只读工具本机拒绝（附言“当前为只读模式”），不转发。
func TestSessionPermission_ObserveBlocksWrites(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Write")
	t.Setenv("FAKE_CLAUDE_TOOL_INPUT", `{"file_path":"in-whitelist.txt","content":"x"}`)
	m, up, auditFile := newSecManager(t, SecurityConfig{Mode: SecurityModeObserve}, func(agentserver.Frame) agentserver.Frame {
		return agentserver.Frame{}
	})
	startPermSession(t, m, "row-obs", "sid-obs", "建文件")
	awaitIdleSnapshot(t, up)

	texts := uploadedTexts(up.snapshot())
	assert.Contains(t, texts, "PERM_DENIED")
	assert.Contains(t, texts, "工具出错：当前为只读模式")
	assert.Contains(t, texts, "本机安全策略已拒绝：Write（observe_readonly）")
	assertNoPermissionRequest(t, up.snapshot())
	assert.Contains(t, readAuditActions(t, auditFile), "policy.denied")
}

// strict 档（或 red=deny）：红色操作本机直接拒绝（“本机策略禁止高风险
// 操作”），即使审批人愿意批准也走不到执行。
func TestSessionPermission_StrictDeniesRed(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Bash")
	t.Setenv("FAKE_CLAUDE_TOOL_INPUT", `{"command":"rm -rf build"}`)
	m, up, _ := newSecManager(t, SecurityConfig{Mode: SecurityModeStrict}, func(agentserver.Frame) agentserver.Frame {
		return agentserver.Frame{}
	})
	startPermSession(t, m, "row-strict", "sid-strict", "清理目录")
	awaitIdleSnapshot(t, up)

	texts := uploadedTexts(up.snapshot())
	assert.Contains(t, texts, "PERM_DENIED")
	assert.Contains(t, texts, "工具出错：本机策略禁止高风险操作")
	assertNoPermissionRequest(t, up.snapshot())
}

// —— 放行路径（请求帧带本机分级） ——

// 放行的请求帧带本机判定的 risk 与 risk_reasons：黄档（白名单内编辑）、
// 红档（sudo 命令，standard+ask 仍转发）、绿档（只读工具）。
func TestSessionPermission_ForwardedFramesCarryRisk(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Bash")
	// sudo 命中 RiskFlags → 红档；standard+red=ask 仍转发（审批卡强红警告）。
	t.Setenv("FAKE_CLAUDE_TOOL_INPUT", `{"command":"sudo systemctl restart x"}`)
	m, up, auditFile := newSecManager(t, SecurityConfig{}, func(frame agentserver.Frame) agentserver.Frame {
		return agentserver.Frame{
			Type:         agentserver.FramePermissionDecision,
			SessionRowID: frame.SessionRowID,
			ToolUseID:    frame.ToolUseID,
			Decision:     agentserver.PermissionDecisionDeny,
			Message:      "web 拒绝",
		}
	})
	startPermSession(t, m, "row-risk", "sid-risk", "重启服务")
	awaitIdleSnapshot(t, up)

	ask := permissionAskOf(up.snapshot())
	require.NotNil(t, ask, "放行的请求必须上传")
	assert.Equal(t, RiskRed, ask.Risk)
	assert.Equal(t, []string{"use_sudo"}, ask.RiskReasons)
	assert.Contains(t, readAuditActions(t, auditFile), "permission.request")
	assert.Contains(t, readAuditActions(t, auditFile), "permission.decision")
}

// 绿档：只读工具的请求照常转发，risk=green（入口门由票 24 签名门禁负责，
// 这里只锁分级正确）。
func TestSessionPermission_GreenToolForwarded(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Grep")
	t.Setenv("FAKE_CLAUDE_TOOL_INPUT", `{"pattern":"todo"}`)
	m, up, _ := newSecManager(t, SecurityConfig{}, func(frame agentserver.Frame) agentserver.Frame {
		return agentserver.Frame{
			Type:         agentserver.FramePermissionDecision,
			SessionRowID: frame.SessionRowID,
			ToolUseID:    frame.ToolUseID,
			Decision:     agentserver.PermissionDecisionAllow,
			UpdatedInput: frame.ToolInput,
		}
	})
	startPermSession(t, m, "row-green", "sid-green", "搜代码")
	awaitIdleSnapshot(t, up)

	ask := permissionAskOf(up.snapshot())
	require.NotNil(t, ask)
	assert.Equal(t, RiskGreen, ask.Risk)
	texts := uploadedTexts(up.snapshot())
	assert.Contains(t, texts, "PERM_ALLOWED")
}
