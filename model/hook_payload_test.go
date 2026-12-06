package model

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 真实载荷样例，逐字取自 .scratch/spike/spike-log-run1.jsonl（run1
// 的调用 #1、#10、#18、#30 的 raw_body；Claude Code 2.1.91 实测）。
// 真实载荷带 transcript_path、prompt_id、effort、permission_suggestions、
// session_crons 等多余字段——解码必须忽略它们而不是报错。
const (
	// 调用 #1：UserPromptSubmit。提示词里的 U+FFFD 是原型日志记录时的既存内容。
	spikeUserPromptSubmit = `{"session_id":"e57e4a57-04fd-45dd-823f-50a2f9353c63","transcript_path":"C:\\Users\\mylum\\.claude\\projects\\e--Workspace-plugins-automail-hermes-spike\\e57e4a57-04fd-45dd-823f-50a2f9353c63.jsonl","cwd":"e:\\Workspace\\plugins\\automail\\hermes-spike","prompt_id":"d3e57a72-ea77-46ea-8517-3238abe5ed7f","permission_mode":"acceptEdits","hook_event_name":"UserPromptSubmit","prompt":"<ide_opened_file>The user opened the file in the IDE.\n你好，只回复收到"}`

	// 调用 #10：PermissionRequest，带 permission_suggestions（不透传，FINDINGS）。
	spikePermissionRequest = `{"session_id":"e57e4a57-04fd-45dd-823f-50a2f9353c63","transcript_path":"C:\\Users\\mylum\\.claude\\projects\\e--Workspace-plugins-automail-hermes-spike\\e57e4a57-04fd-45dd-823f-50a2f9353c63.jsonl","cwd":"e:\\Workspace\\plugins\\automail\\hermes-spike","prompt_id":"8abe21fd-d45c-4419-8fb0-4c96ed273f5c","permission_mode":"acceptEdits","effort":{"level":"high"},"hook_event_name":"PermissionRequest","tool_name":"Bash","tool_input":{"command":"bash -c \"echo spike-remote\"","description":"Run echo spike-remote via explicit bash invocation"},"permission_suggestions":[{"type":"addRules","rules":[{"toolName":"Bash","ruleContent":"bash -c \"echo spike-remote\""}],"behavior":"allow","destination":"localSettings"}]}`

	// 调用 #18：SessionEnd。
	spikeSessionEnd = `{"session_id":"e57e4a57-04fd-45dd-823f-50a2f9353c63","transcript_path":"C:\\Users\\mylum\\.claude\\projects\\e--Workspace-plugins-automail-hermes-spike\\e57e4a57-04fd-45dd-823f-50a2f9353c63.jsonl","cwd":"e:\\Workspace\\plugins\\automail\\hermes-spike","prompt_id":"f39c90a6-f7af-42c5-8754-6fc8f02a33f6","hook_event_name":"SessionEnd","reason":"other"}`

	// 调用 #30：Stop，带 session_crons（FINDINGS：background_tasks 的判断同样要看它）。
	spikeStop = `{"session_id":"e57e4a57-04fd-45dd-823f-50a2f9353c63","transcript_path":"C:\\Users\\mylum\\.claude\\projects\\e--Workspace-plugins-automail-hermes-spike\\e57e4a57-04fd-45dd-823f-50a2f9353c63.jsonl","cwd":"e:\\Workspace\\plugins\\automail\\hermes-spike","prompt_id":"ef348050-2c6e-491a-81b6-839045b8f6b8","permission_mode":"acceptEdits","effort":{"level":"high"},"hook_event_name":"Stop","stop_hook_active":false,"last_assistant_message":"再来一次","background_tasks":[],"session_crons":[]}`
)

func TestHookEventFromPath(t *testing.T) {
	cases := []struct {
		path      string
		event     string
		handledOK bool
	}{
		{HookPathUserPromptSubmit, HookEventUserPromptSubmit, true},
		{HookPathPermissionRequest, HookEventPermissionRequest, true},
		{HookPathStop, HookEventStop, true},
		{HookPathSessionEnd, HookEventSessionEnd, true},
		{HookPathStopFailure, HookEventStopFailure, true},
		{HookPathNotification, HookEventNotification, true},
		{"PreToolUse", "", false},
		{"SessionStart", "", false},
		{"", "", false},
		{"user-prompt-submit/extra", "", false},
	}
	for _, tc := range cases {
		event, ok := HookEventFromPath(tc.path)
		assert.Equal(t, tc.handledOK, ok, "path %q", tc.path)
		assert.Equal(t, tc.event, event, "path %q", tc.path)
	}
}

// TestIsReminderHookEvent 附加提醒事件（票 P2-02）不在 event_policy 的
// 封闭键里：只提醒、不决策，接入由生成的 hook 配置表达。
func TestIsReminderHookEvent(t *testing.T) {
	assert.True(t, IsReminderHookEvent(HookEventStopFailure))
	assert.True(t, IsReminderHookEvent(HookEventNotification))
	assert.False(t, IsReminderHookEvent(HookEventStop))
	assert.False(t, IsReminderHookEvent(HookEventPermissionRequest))
	assert.False(t, IsReminderHookEvent(HookEventUserPromptSubmit))
	assert.False(t, IsReminderHookEvent(HookEventSessionEnd))
	assert.False(t, IsReminderHookEvent("PreToolUse"))
}

func TestProjectNameFromCWD(t *testing.T) {
	cases := []struct {
		cwd  string
		want string
	}{
		{"e:\\Workspace\\plugins\\automail\\hermes-spike", "hermes-spike"},
		{"/home/x/hermes/", "hermes"},
		{"relative/path/project", "project"},
		{"single", "single"},
		{"", ""},
		{"e:\\", ""},
		{"/", ""},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, ProjectNameFromCWD(tc.cwd), "cwd %q", tc.cwd)
	}
}

// TestDecodeUserPromptSubmit 表驱动：真实形态、缺 session_id、畸形 JSON。
func TestDecodeUserPromptSubmit(t *testing.T) {
	t.Run("真实载荷形态", func(t *testing.T) {
		got, err := DecodeUserPromptSubmit([]byte(spikeUserPromptSubmit))
		require.NoError(t, err)
		assert.Equal(t, "e57e4a57-04fd-45dd-823f-50a2f9353c63", got.SessionID)
		assert.Equal(t, `e:\Workspace\plugins\automail\hermes-spike`, got.CWD)
		assert.Equal(t, "", got.AgentID, "主会话没有 agent_id")
	})

	t.Run("子代理带 agent_id", func(t *testing.T) {
		got, err := DecodeUserPromptSubmit([]byte(`{"session_id":"s1","cwd":"/x/y","agent_id":"agent-7"}`))
		require.NoError(t, err)
		assert.Equal(t, "agent-7", got.AgentID)
	})

	t.Run("缺session_id", func(t *testing.T) {
		_, err := DecodeUserPromptSubmit([]byte(`{"cwd":"/x/y"}`))
		require.ErrorIs(t, err, ErrHookPayload)
	})

	t.Run("session_id为空串", func(t *testing.T) {
		_, err := DecodeUserPromptSubmit([]byte(`{"session_id":""}`))
		require.ErrorIs(t, err, ErrHookPayload)
	})

	t.Run("畸形JSON", func(t *testing.T) {
		_, err := DecodeUserPromptSubmit([]byte(`{"session_id":`))
		require.ErrorIs(t, err, ErrHookPayload)
	})

	t.Run("session_title只在自定义标题时出现", func(t *testing.T) {
		got, err := DecodeUserPromptSubmit([]byte(`{"session_id":"s1","session_title":"修复登录页"}`))
		require.NoError(t, err)
		assert.Equal(t, "修复登录页", got.SessionTitle)

		plain, err := DecodeUserPromptSubmit([]byte(`{"session_id":"s1","cwd":"/x/y"}`))
		require.NoError(t, err)
		assert.Equal(t, "", plain.SessionTitle, "没有 session_title 键时为空串")
	})
}

// TestDecodeStopFailure 一轮异常结束的载荷（票 P2-02）：error 与
// last_assistant_message 都可缺。
func TestDecodeStopFailure(t *testing.T) {
	got, err := DecodeStopFailure([]byte(`{"session_id":"s1","cwd":"/x/y","error":"API Error 500","last_assistant_message":"写到一半"}`))
	require.NoError(t, err)
	assert.Equal(t, "s1", got.SessionID)
	assert.Equal(t, "API Error 500", got.Error)
	assert.Equal(t, "写到一半", got.LastAssistantMessage)

	minimal, err := DecodeStopFailure([]byte(`{"session_id":"s1"}`))
	require.NoError(t, err)
	assert.Equal(t, "", minimal.Error)
	assert.Equal(t, "", minimal.LastAssistantMessage)

	_, err = DecodeStopFailure([]byte(`{"error":"boom"}`))
	require.ErrorIs(t, err, ErrHookPayload)
}

// TestDecodeNotification 本机通知类载荷（票 P2-02）：只取分派需要的字段。
func TestDecodeNotification(t *testing.T) {
	got, err := DecodeNotification([]byte(`{"session_id":"s1","notification_type":"permission_prompt","message":"Claude needs your permission"}`))
	require.NoError(t, err)
	assert.Equal(t, "s1", got.SessionID)
	assert.Equal(t, NotificationTypePermissionPrompt, got.NotificationType)

	_, err = DecodeNotification([]byte(`{"notification_type":"idle_prompt"}`))
	require.ErrorIs(t, err, ErrHookPayload)
}

func TestDecodePermissionRequest(t *testing.T) {
	t.Run("真实载荷形态", func(t *testing.T) {
		got, err := DecodePermissionRequest([]byte(spikePermissionRequest))
		require.NoError(t, err)
		assert.Equal(t, "e57e4a57-04fd-45dd-823f-50a2f9353c63", got.SessionID)
		assert.Equal(t, `e:\Workspace\plugins\automail\hermes-spike`, got.CWD)
		assert.Equal(t, "Bash", got.ToolName)
		assert.Equal(t, "acceptEdits", got.PermissionMode)
		assert.Equal(t, "", got.AgentID)
		// tool_input 保留原始字节，供带答案的回应原样放回 updatedInput（票 07）。
		var input map[string]any
		require.NoError(t, json.Unmarshal(got.ToolInput, &input))
		assert.Equal(t, `bash -c "echo spike-remote"`, input["command"])
		assert.Equal(t, "Run echo spike-remote via explicit bash invocation", input["description"])
	})

	t.Run("缺tool_input时为nil", func(t *testing.T) {
		got, err := DecodePermissionRequest([]byte(`{"session_id":"s1","tool_name":"Bash"}`))
		require.NoError(t, err)
		assert.Nil(t, got.ToolInput)
	})

	t.Run("缺session_id与畸形JSON", func(t *testing.T) {
		_, err := DecodePermissionRequest([]byte(`{"tool_name":"Bash"}`))
		require.ErrorIs(t, err, ErrHookPayload)
		_, err = DecodePermissionRequest([]byte(`not json`))
		require.ErrorIs(t, err, ErrHookPayload)
	})
}

func TestDecodeStop(t *testing.T) {
	t.Run("真实载荷形态", func(t *testing.T) {
		got, err := DecodeStop([]byte(spikeStop))
		require.NoError(t, err)
		assert.Equal(t, "e57e4a57-04fd-45dd-823f-50a2f9353c63", got.SessionID)
		assert.Equal(t, `e:\Workspace\plugins\automail\hermes-spike`, got.CWD)
		assert.Equal(t, "再来一次", got.LastAssistantMessage)
		assert.False(t, got.StopHookActive)
		// background_tasks 与 session_crons：空数组与“有后台任务”都要能区分。
		assert.Equal(t, "[]", string(got.BackgroundTasks))
	})

	t.Run("stop_hook_active为真", func(t *testing.T) {
		got, err := DecodeStop([]byte(`{"session_id":"s1","stop_hook_active":true,"background_tasks":[{"id":"t1"}]}`))
		require.NoError(t, err)
		assert.True(t, got.StopHookActive)
		assert.Contains(t, string(got.BackgroundTasks), "t1")
	})

	t.Run("缺session_id与畸形JSON", func(t *testing.T) {
		_, err := DecodeStop([]byte(`{"stop_hook_active":false}`))
		require.ErrorIs(t, err, ErrHookPayload)
		_, err = DecodeStop([]byte(`{`))
		require.ErrorIs(t, err, ErrHookPayload)
	})
}

func TestDecodeSessionEnd(t *testing.T) {
	t.Run("真实载荷形态", func(t *testing.T) {
		got, err := DecodeSessionEnd([]byte(spikeSessionEnd))
		require.NoError(t, err)
		assert.Equal(t, "e57e4a57-04fd-45dd-823f-50a2f9353c63", got.SessionID)
		assert.Equal(t, "other", got.Reason)
	})

	t.Run("缺session_id与非对象JSON", func(t *testing.T) {
		_, err := DecodeSessionEnd([]byte(`{"reason":"clear"}`))
		require.ErrorIs(t, err, ErrHookPayload)
		_, err = DecodeSessionEnd([]byte(`123`))
		require.ErrorIs(t, err, ErrHookPayload)
	})
}

// TestDecodeErrorsWrapSentinel 解码错误必须包着 ErrHookPayload 哨兵，
// 上层用 errors.Is 判断是否按 failed 处理。
func TestDecodeErrorsWrapSentinel(t *testing.T) {
	bad := []string{`{`, `[]`, `null`, `"text"`, `{"cwd":"/x"}`}
	for _, body := range bad {
		_, err1 := DecodeUserPromptSubmit([]byte(body))
		_, err2 := DecodePermissionRequest([]byte(body))
		_, err3 := DecodeStop([]byte(body))
		_, err4 := DecodeSessionEnd([]byte(body))
		_, err5 := DecodeStopFailure([]byte(body))
		_, err6 := DecodeNotification([]byte(body))
		for i, err := range []error{err1, err2, err3, err4, err5, err6} {
			require.Error(t, err, "body %q decoder %d", body, i)
			require.True(t, errors.Is(err, ErrHookPayload), "body %q decoder %d: %v", body, i, err)
		}
	}
}

// TestDecodeToleratesLargePayload 载荷接近请求体上限（256 KiB）时解码不截断。
func TestDecodeToleratesLargePayload(t *testing.T) {
	big := strings.Repeat("字", 100_000)
	raw := `{"session_id":"s1","cwd":"` + big + `"}`
	got, err := DecodeUserPromptSubmit([]byte(raw))
	require.NoError(t, err)
	assert.Equal(t, big, got.CWD)
}
