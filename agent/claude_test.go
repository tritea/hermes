// stdout 事件解析与子进程托管的用例（票 02）：事件形态对照
// research/cli-capabilities.md 的实测 JSON（脱敏重构），工具结果摘要、
// 崩溃与 stdin 关闭退出都走假 claude。
package main

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 解析矩阵：system/init、assistant（text/tool_use）、user（回显/tool_result
// 字符串/块数组/错误）、result（成功/错误）。
func TestParseClaudeLine(t *testing.T) {
	t.Run("system init 记会话键", func(t *testing.T) {
		ev := parseClaudeLine([]byte(`{"type":"system","subtype":"init","session_id":"s-1","claude_code_version":"2.1.91"}`))
		assert.Equal(t, "system", ev.Type)
		assert.Equal(t, "init", ev.Subtype)
		assert.Equal(t, "s-1", ev.SessionID)
	})

	t.Run("assistant 文本与工具块", func(t *testing.T) {
		ev := parseClaudeLine([]byte(`{"type":"assistant","session_id":"s-1","message":{"role":"assistant","content":[
			{"type":"text","text":"回答文本"},
			{"type":"tool_use","id":"call_1","name":"Bash","input":{"command":"sleep 8 && echo MID1","timeout":8000}}]}}`))
		require.Len(t, ev.Blocks, 2)
		assert.Equal(t, "text", ev.Blocks[0].Kind)
		assert.Equal(t, "回答文本", ev.Blocks[0].Text)
		assert.Equal(t, "tool_use", ev.Blocks[1].Kind)
		assert.Equal(t, "Bash", ev.Blocks[1].ToolName)
		assert.Equal(t, "sleep 8 && echo MID1", ev.Blocks[1].ToolInput["command"], "input 完整留在本机做摘要")
	})

	t.Run("user 回显带 isReplay", func(t *testing.T) {
		ev := parseClaudeLine([]byte(`{"type":"user","isReplay":true,"session_id":"s-1","message":{"role":"user","content":[{"type":"text","text":"第一条"}]}}`))
		assert.Equal(t, "user", ev.Type)
		assert.True(t, ev.IsReplay)
		require.Len(t, ev.Blocks, 1)
		assert.Equal(t, "第一条", ev.Blocks[0].Text)
	})

	t.Run("tool_result 字符串与块数组", func(t *testing.T) {
		ev := parseClaudeLine([]byte(`{"type":"user","session_id":"s-1","message":{"content":[
			{"type":"tool_result","tool_use_id":"call_1","content":"MID1"}]}}`))
		require.Len(t, ev.Blocks, 1)
		assert.Equal(t, "tool_result", ev.Blocks[0].Kind)
		assert.Equal(t, "MID1", ev.Blocks[0].Text)

		ev = parseClaudeLine([]byte(`{"type":"user","session_id":"s-1","message":{"content":[
			{"type":"tool_result","tool_use_id":"call_2","is_error":true,"content":[{"type":"text","text":"Exit code 137\n[Request interrupted by user for tool use]"}]}]}}`))
		require.Len(t, ev.Blocks, 1)
		assert.True(t, ev.Blocks[0].IsError)
		assert.Contains(t, ev.Blocks[0].Text, "Exit code 137")
	})

	t.Run("result 成功与错误", func(t *testing.T) {
		ev := parseClaudeLine([]byte(`{"type":"result","subtype":"success","session_id":"s-1","is_error":false,
			"duration_ms":3300,"num_turns":2,"result":"最终文本","stop_reason":"end_turn"}`))
		assert.Equal(t, "result", ev.Type)
		assert.Equal(t, "success", ev.Subtype)
		assert.False(t, ev.IsError)
		assert.Equal(t, 2, ev.NumTurns)
		assert.Equal(t, int64(3300), ev.DurationMS)
		assert.Equal(t, "最终文本", ev.ResultText)

		ev = parseClaudeLine([]byte(`{"type":"result","subtype":"error_during_execution","session_id":"s-1","is_error":true,
			"num_turns":0,"errors":["No conversation found with session ID: x"]}`))
		assert.True(t, ev.IsError)
		require.Len(t, ev.Errors, 1)
	})

	t.Run("未知类型与畸形行不崩溃", func(t *testing.T) {
		ev := parseClaudeLine([]byte(`{"type":"stream_event","session_id":"s-1","event":{"type":"message_start"}}`))
		assert.Equal(t, "stream_event", ev.Type)
		ev = parseClaudeLine([]byte(`这不是 JSON`))
		assert.Empty(t, ev.Type)
	})
}

// 归一化：tool_use 只上传工具名，任何参数都不出代理（票 48，spec 决策
// 54 B）——参数可能是整段代码/命令/大文件内容，完整 input 永远留在本机。
func TestNormalizeEvent_ToolUseNameOnly(t *testing.T) {
	long := strings.Repeat("长", 300)
	ev := parseClaudeLine([]byte(`{"type":"assistant","session_id":"s-1","message":{"content":[
		{"type":"tool_use","name":"Write","input":{"file_path":"C:/secret/x.md","content":"` + long + `","opts":{"a":1}}}]}}`))
	msgs, _ := normalizeEvent(ev)
	require.Len(t, msgs, 1)
	assert.Equal(t, "assistant", msgs[0].Role)
	assert.Equal(t, "调用工具 Write", msgs[0].Text, "只有工具名，不带参数")
	assert.NotContains(t, msgs[0].Text, "file_path", "参数名也不上传")
	assert.NotContains(t, msgs[0].Text, "C:/secret/x.md", "完整 input 不出代理")
	assert.NotContains(t, msgs[0].Text, long)
}

// 归一化：thinking 块不上传（内部推理不出代理）。
func TestNormalizeEvent_ThinkingSkipped(t *testing.T) {
	ev := parseClaudeLine([]byte(`{"type":"assistant","session_id":"s-1","message":{"content":[
		{"type":"thinking","thinking":"内部推理内容","signature":"sig"},
		{"type":"text","text":"可见回答"}]}}`))
	msgs, _ := normalizeEvent(ev)
	require.Len(t, msgs, 1)
	assert.Equal(t, "可见回答", msgs[0].Text)
}

// 子进程全链路：spawn → 写消息 → init/回显/assistant/result → 关 stdin 退出。
func TestSpawnClaude_FullTurnAndExit(t *testing.T) {
	p, err := spawnClaude(t.Context(), fakeClaudePath, t.TempDir(), claudeArgs("start", "sid-spawn"))
	require.NoError(t, err)

	require.NoError(t, p.SendUserMessage("你好"))
	var gotInit, gotResult bool
	deadline := time.After(10 * time.Second)
	for !(gotInit && gotResult) {
		select {
		case ev, ok := <-p.Events():
			require.True(t, ok, "事件流提前关闭")
			if ev.Type == "system" && ev.Subtype == "init" {
				assert.Equal(t, "sid-spawn", ev.SessionID, "--session-id 预分配的会话键")
				gotInit = true
			}
			if ev.Type == "result" {
				assert.False(t, ev.IsError)
				gotResult = true
			}
		case <-deadline:
			t.Fatal("10 秒内没有走完整轮")
		}
	}

	// interrupt 控制帧可写（假 claude 回 control_response）。
	require.NoError(t, p.Interrupt())
	require.NoError(t, p.CloseStdin())
	select {
	case <-p.Wait():
	case <-time.After(5 * time.Second):
		t.Fatal("stdin 关闭后进程应退出")
	}
	assert.NoError(t, p.ExitError(), "最后一轮成功 → 退出码 0")
}

// 崩溃：进程非零退出可感知（ExitError）。
func TestSpawnClaude_CrashDetected(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_CRASH_MS", "80")
	p, err := spawnClaude(t.Context(), fakeClaudePath, t.TempDir(), nil)
	require.NoError(t, err)
	select {
	case <-p.Wait():
		require.Error(t, p.ExitError(), "exit 1 应带错误")
	case <-time.After(5 * time.Second):
		t.Fatal("崩溃的进程没有被感知")
	}
}

// 启动参数：start/resume/fork 三种形态（research 第 3 节）。
func TestClaudeArgs(t *testing.T) {
	assert.Equal(t, []string{"--session-id", "s1"}, claudeArgs("start", "s1"))
	assert.Equal(t, []string{"--resume", "s1"}, claudeArgs("resume", "s1"))
	assert.Equal(t, []string{"--resume", "s1", "--fork-session"}, claudeArgs("fork", "s1"))
	assert.Nil(t, claudeArgs("unknown", "s1"))
}
