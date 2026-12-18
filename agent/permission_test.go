// 权限转发的用例（票 03，BDD）：spawn 参数带 --permission-prompt-tool
// stdio 且永不带 bypass；can_use_tool 控制帧 → permission.request 上传 →
// 服务器决策帧 → control_response 写回（allow 放行执行 / deny 附言拒回 /
// deny_interrupt 附带 interrupt）。协议事实对照 research 第 4 节，
// 全部跑权限模式的假 claude（FAKE_CLAUDE_PERMISSIONS=1），不碰真 claude。
package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// 票 03（spec 3 决策 7）：spawn 参数必须带 --permission-prompt-tool stdio
// （权限请求以控制帧走 stdout）与 --permission-mode default；参数只由
// baseClaudeArgs 与 claudeArgs 组装，服务器没有任何通道注入
// bypassPermissions / --dangerously-skip-permissions——这里锁死这三个事实。
func TestClaudeSpawnArgs_PermissionStdioNeverBypass(t *testing.T) {
	args := append(append(append(append([]string{}, baseClaudeArgs()...),
		claudeArgs("start", "sid-1")...),
		claudeArgs("resume", "sid-2")...),
		claudeArgs("fork", "sid-3")...)
	joined := strings.Join(args, " ")
	assert.Contains(t, joined, "--permission-prompt-tool stdio")
	assert.Contains(t, joined, "--permission-mode default")
	assert.NotContains(t, joined, "bypassPermissions")
	assert.NotContains(t, joined, "--dangerously-skip-permissions")
}

// TestParseClaudeLine_PermissionControlFrame 是控制帧解析的纯函数用例
// （票 03 后补）：can_use_tool 折成内部 permission_request 事件，
// request_id 与 request.tool_use_id 分离、input 原样保留；其他控制帧
// （如 interrupt 回执）保持原类型、不产生权限载荷。
func TestParseClaudeLine_PermissionControlFrame(t *testing.T) {
	ev := parseClaudeLine([]byte(`{"type":"control_request","request_id":"req-1","request":{
		"subtype":"can_use_tool","tool_name":"Bash","tool_use_id":"call-1",
		"input":{"command":"npm test","timeout":8000}}}`))
	assert.Equal(t, eventPermissionRequest, ev.Type)
	require.NotNil(t, ev.Permission)
	assert.Equal(t, "req-1", ev.Permission.RequestID, "request_id 是 control_response 的关联键")
	assert.Equal(t, "call-1", ev.Permission.ToolUseID, "tool_use_id 是服务器请求行的关联键")
	assert.Equal(t, "Bash", ev.Permission.ToolName)
	assert.JSONEq(t, `{"command":"npm test","timeout":8000}`, string(ev.Permission.Input),
		"input 必须原样保留（allow 的 updatedInput 靠它回填）")

	other := parseClaudeLine([]byte(`{"type":"control_request","request_id":"req-2","request":{"subtype":"interrupt"}}`))
	assert.Nil(t, other.Permission, "非 can_use_tool 控制帧不产生权限载荷")
	assert.NotEqual(t, eventPermissionRequest, other.Type)
}

// scriptUpstream 是可编程的上游：记录全部帧，看到权限请求帧时按剧本
// 回一条决策帧给会话管理器（代替服务器与 web 审批）。
type scriptUpstream struct {
	mu     sync.Mutex
	frames []agentserver.Frame
	// decide 收到权限请求帧时返回应答的决策帧；nil 或零帧表示不应答。
	decide func(frame agentserver.Frame) agentserver.Frame
	mgr    *SessionManager
}

func (u *scriptUpstream) Send(frame agentserver.Frame) error {
	u.mu.Lock()
	u.frames = append(u.frames, frame)
	decide := u.decide
	mgr := u.mgr
	u.mu.Unlock()
	if frame.Type == agentserver.FramePermissionRequest && decide != nil && mgr != nil {
		if reply := decide(frame); reply.Type != "" {
			mgr.HandleCommand(reply)
		}
	}
	return nil
}

func (u *scriptUpstream) snapshot() []agentserver.Frame {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]agentserver.Frame, len(u.frames))
	copy(out, u.frames)
	return out
}

func (u *scriptUpstream) awaitFrames(t *testing.T, want int) []agentserver.Frame {
	t.Helper()
	require.Eventually(t, func() bool {
		return len(u.snapshot()) >= want
	}, 5*time.Second, 10*time.Millisecond, "应在超时前收到至少 %d 帧，实际 %d", want, len(u.snapshot()))
	return u.snapshot()
}

// newRelayManager 构造带剧本上游的会话管理器（权限转发用例）。
func newRelayManager(t *testing.T, decide func(agentserver.Frame) agentserver.Frame) (*SessionManager, *scriptUpstream) {
	t.Helper()
	up := &scriptUpstream{decide: decide}
	cfg := SessionConfig{
		Folders:     []string{t.TempDir()},
		MaxSessions: 2,
		ClaudePath:  fakeClaudePath,
		Upstream:    up,
		Clock:       systemClock{},
		Log:         testLogger(t),
		// 票 23：测试环境透传假 claude 行为开关（见 agent_test.go 的 WHY）。
		// 票 24：既有转发行为用例显式关闭签名门禁（生产默认 all）。
		Security: SecurityConfig{EnvAllow: []string{"*"}, RequireSigned: SecuritySignOff},
	}
	m := NewSessionManager(cfg)
	up.mgr = m
	t.Cleanup(func() { m.Shutdown(2 * time.Second) })
	return m, up
}

// permissionAskOf 取快照里的权限请求帧。
func permissionAskOf(frames []agentserver.Frame) *agentserver.Frame {
	for i := range frames {
		if frames[i].Type == agentserver.FramePermissionRequest {
			return &frames[i]
		}
	}
	return nil
}

// uploadedTexts 汇总快照里全部上传消息的文本。
func uploadedTexts(frames []agentserver.Frame) []string {
	var texts []string
	for i := range frames {
		if frames[i].Type != agentserver.FrameMessagesAppend {
			continue
		}
		for _, msg := range frames[i].Messages {
			texts = append(texts, msg.Text)
		}
	}
	return texts
}

// awaitState 等会话上报指定状态后返回快照。
func awaitState(t *testing.T, up *scriptUpstream, state string) []agentserver.Frame {
	t.Helper()
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == state {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "应上报 %s 状态", state)
	return up.snapshot()
}

// allow 全链路：can_use_tool → permission.request（tool_use_id、工具名、
// 原样 input、挂行 ID）→ 决策 allow（updatedInput 原样回传）→
// control_response 写回 → 假 claude 放行工具执行（tool_result + 标记），
// 会话照常走到 idle（spec 3.7：审批放行后继续本轮）。
func TestSessionPermissionRelay_AllowReachesClaude(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Write")
	t.Setenv("FAKE_CLAUDE_TOOL_INPUT", `{"file_path":"C:/work/demo/a.txt","content":"hi"}`)
	m, up := newRelayManager(t, func(frame agentserver.Frame) agentserver.Frame {
		return agentserver.Frame{
			Type:            agentserver.FramePermissionDecision,
			SessionRowID:    frame.SessionRowID,
			ClaudeSessionID: frame.ClaudeSessionID,
			ToolUseID:       frame.ToolUseID,
			Decision:        agentserver.PermissionDecisionAllow,
			UpdatedInput:    frame.ToolInput, // web 审批 allow：原样 input 回填 updatedInput
		}
	})
	startSession(t, m, startOf(m), "row-perm", "sid-perm", "建一个文件")

	frames := awaitState(t, up, agentserver.SessionStateIdle)
	ask := permissionAskOf(frames)
	require.NotNil(t, ask, "权限请求帧必须上传")
	assert.Equal(t, "row-perm", ask.SessionRowID, "上传帧挂会话行 ID")
	assert.Equal(t, "Write", ask.ToolName)
	assert.Equal(t, "call_fake_perm_1", ask.ToolUseID)
	assert.JSONEq(t, `{"file_path":"C:/work/demo/a.txt","content":"hi"}`,
		string(ask.ToolInput), "input 原样上传（allow 的 updatedInput 靠它回填）")

	texts := uploadedTexts(frames)
	assert.Contains(t, texts, "PERM_ALLOWED", "假 claude 收到 allow 回执后打印放行标记")
	for _, text := range texts {
		assert.False(t, strings.HasPrefix(text, "工具结果："), "成功的工具结果不上传（票 48）")
	}
}

// deny：决策 deny（附言）→ control_response deny message → 假 claude 拒绝
// 工具调用（tool_result is_error 带附言）并继续收尾——拒绝只挡这一次调用，
// 不打断会话（spec 3.7）。
func TestSessionPermissionRelay_DenyWithMessage(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Write")
	t.Setenv("FAKE_CLAUDE_TOOL_INPUT", `{"file_path":"C:/work/demo/a.txt","content":"hi"}`)
	m, up := newRelayManager(t, func(frame agentserver.Frame) agentserver.Frame {
		return agentserver.Frame{
			Type:         agentserver.FramePermissionDecision,
			SessionRowID: frame.SessionRowID,
			ToolUseID:    frame.ToolUseID,
			Decision:     agentserver.PermissionDecisionDeny,
			Message:      "审批超时",
		}
	})
	startSession(t, m, startOf(m), "row-deny", "sid-deny", "建一个文件")

	frames := awaitState(t, up, agentserver.SessionStateIdle)
	require.NotNil(t, permissionAskOf(frames), "权限请求帧必须上传")
	texts := uploadedTexts(frames)
	assert.Contains(t, texts, "PERM_DENIED", "假 claude 收到 deny 回执后打印拒绝标记")
	assert.Contains(t, texts, "工具出错：", "拒绝的工具结果只留固定文案（内容不上传，票 48）")
}

// deny_interrupt：决策 deny 另带 Interrupt → 先写 deny 回执、再补发
// interrupt 控制帧打断当前轮（票 39：打断痕迹与收尾 result 走“已停止”
// 白话形态——权限卡已在上方说明“拒绝并停止”，标签刻意共用，见
// stopmarker.go）。
func TestSessionPermissionRelay_DenyInterruptAlsoInterrupts(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Write")
	t.Setenv("FAKE_CLAUDE_TOOL_INPUT", `{"file_path":"C:/work/demo/a.txt","content":"hi"}`)
	// INTERRUPT_MARKER 让假 claude 同步补发 INTERRUPT_RECEIVED（补发 interrupt
	// 控制帧的断言）；INTERRUPT_ABORT 让握手期间到达的打断改出被打断的轮
	// （真 CLI 的 Esc 语义，票 39 的“已停止”断言依赖）；STDIN_LOG 记录到
	// 达序，钉住“deny 回执先于 interrupt 写入 claude”的顺序。
	t.Setenv("FAKE_CLAUDE_INTERRUPT_MARKER", "1")
	t.Setenv("FAKE_CLAUDE_INTERRUPT_ABORT", "1")
	stdinLog := filepath.Join(t.TempDir(), "stdin.log")
	t.Setenv("FAKE_CLAUDE_STDIN_LOG", stdinLog)
	m, up := newRelayManager(t, func(frame agentserver.Frame) agentserver.Frame {
		return agentserver.Frame{
			Type:         agentserver.FramePermissionDecision,
			SessionRowID: frame.SessionRowID,
			ToolUseID:    frame.ToolUseID,
			Decision:     agentserver.PermissionDecisionDeny,
			Message:      "拒绝并停止",
			Interrupt:    true,
		}
	})
	startSession(t, m, startOf(m), "row-int", "sid-int", "建一个文件")

	frames := awaitState(t, up, agentserver.SessionStateIdle)
	texts := uploadedTexts(frames)
	assert.Contains(t, texts, "INTERRUPT_RECEIVED", "deny_interrupt 额外补发 interrupt 控制帧")
	assert.Contains(t, texts, "工具出错：", "拒绝的工具结果只留固定文案（票 48）")
	assert.NotContains(t, texts, "[Request interrupted by user]", "打断标记不上传（票 39）")
	turnEnds := turnEndLines(up.snapshot(), "row-int")
	require.Len(t, turnEnds, 1, "被打断的轮应恰好一条轮次结束行，实际：%v", turnEnds)
	assert.Regexp(t, `^本轮结束（已停止，\d+ 轮，耗时 \d+\.\ds）$`, turnEnds[0],
		"deny_interrupt 的轮走“已停止”白话形态")

	// 轮已收尾（idle 到位）：按假 claude 的 stdin 到达序断言写入顺序——
	// deny 回执先于 interrupt 控制帧（拒绝回执与打断的先后是安全语义，
	// 代码结构保证，这里钉住）。
	kinds := stdinLogKinds(t, stdinLog)
	denyIdx, interruptIdx := -1, -1
	for i, k := range kinds {
		if k == "control_response/success" && denyIdx < 0 {
			denyIdx = i
		}
		if k == "control_request/interrupt" && interruptIdx < 0 {
			interruptIdx = i
		}
	}
	require.GreaterOrEqual(t, denyIdx, 0, "deny 回执应出现在 stdin 帧日志，实际：%v", kinds)
	require.GreaterOrEqual(t, interruptIdx, 0, "interrupt 控制帧应出现在 stdin 帧日志，实际：%v", kinds)
	require.Less(t, denyIdx, interruptIdx, "deny 回执先于 interrupt 写入 claude")
}

// stdinLogKinds 读假 claude 的 stdin 帧日志（FAKE_CLAUDE_STDIN_LOG，每行一
// 个帧类别，到达序）。
func stdinLogKinds(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err, "假 claude 的 stdin 帧日志应已写出")
	var out []string
	for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// 进程在等待决策期间退出：等待解除、会话收尾上报 exited——relay 协程
// 不挂死（服务器总会给回执，但进程崩溃是本机事实，等不得）。
func TestSessionPermissionRelay_ProcessExitUnblocksWait(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Write")
	t.Setenv("FAKE_CLAUDE_PERM_CRASH_MS", "80")
	m, up := newRelayManager(t, func(agentserver.Frame) agentserver.Frame {
		return agentserver.Frame{} // 不应答：决策永远不来
	})
	startSession(t, m, startOf(m), "row-crash", "sid-crash", "建一个文件")

	// 崩溃打断本轮（无 result）：spawning、running、回显与权限请求四帧
	// 到位（握手开始即上传），之后进程退出。
	frames := up.awaitFrames(t, 4)
	require.NotNil(t, permissionAskOf(frames), "权限请求帧必须先上传")

	require.Eventually(t, func() bool {
		return m.Count() == 0
	}, 5*time.Second, 10*time.Millisecond, "进程退出后会话必须收尾（等待被进程退出解除）")
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateExited {
				return true
			}
		}
		return false
	}, 2*time.Second, 10*time.Millisecond, "应上报 exited")
}

// 未知会话的决策帧：回 error 帧（unknown_session），不碰任何会话。
func TestPermissionDecision_UnknownSessionRepliesError(t *testing.T) {
	m, up := newRelayManager(t, nil)
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FramePermissionDecision, SessionRowID: "row-missing", ToolUseID: "call_x",
	})
	frames := up.awaitFrames(t, 1)
	assert.Equal(t, agentserver.FrameError, frames[0].Type)
	assert.Equal(t, "unknown_session", frames[0].Error)
	assert.Equal(t, agentserver.FramePermissionDecision, frames[0].Received)
}
