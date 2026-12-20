package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// agent_messages 的封闭词汇与 Token 用途词汇的用例（票 01，ADR-0013）。
// 封闭词汇只增不改：user/assistant/system 与 text/image 是全部合法值。

func TestIsValidAgentMessageRole(t *testing.T) {
	for _, role := range []string{
		AgentMessageRoleUser, AgentMessageRoleAssistant, AgentMessageRoleSystem,
	} {
		assert.True(t, IsValidAgentMessageRole(role), "role %q 应该合法", role)
	}
	for _, role := range []string{"", "tool", "user_tool", "User"} {
		assert.False(t, IsValidAgentMessageRole(role), "role %q 应该不合法", role)
	}
}

func TestIsValidAgentMessageContentType(t *testing.T) {
	// text 是本票唯一落地的内容类型；image 只进词汇预留，不进处理逻辑。
	for _, ct := range []string{AgentMessageContentTypeText, AgentMessageContentTypeImage} {
		assert.True(t, IsValidAgentMessageContentType(ct), "content_type %q 应该合法", ct)
	}
	for _, ct := range []string{"", "audio", "TEXT"} {
		assert.False(t, IsValidAgentMessageContentType(ct), "content_type %q 应该不合法", ct)
	}
}

func TestValidateAgentMessage(t *testing.T) {
	assert.Empty(t, ValidateAgentMessage(AgentMessageRoleUser, AgentMessageContentTypeText))
	assert.Empty(t, ValidateAgentMessage(AgentMessageRoleAssistant, AgentMessageContentTypeImage))

	roleIssues := ValidateAgentMessage("robot", AgentMessageContentTypeText)
	assert.Len(t, roleIssues, 1)
	assert.Equal(t, "role", roleIssues[0].Field)
	assert.Equal(t, "oneof", roleIssues[0].Rule)

	ctIssues := ValidateAgentMessage(AgentMessageRoleUser, "audio")
	assert.Len(t, ctIssues, 1)
	assert.Equal(t, "content_type", ctIssues[0].Field)
}

func TestIsAPITokenPurpose(t *testing.T) {
	// purpose=agent 是票 01 新增的第二个用途（ADR-0013）；hooks 保持不变。
	assert.True(t, IsAPITokenPurpose(APITokenPurposeHooks))
	assert.True(t, IsAPITokenPurpose(APITokenPurposeAgent))
	assert.False(t, IsAPITokenPurpose(""))
	assert.False(t, IsAPITokenPurpose("future"))
	assert.False(t, IsAPITokenPurpose("Agent"))
}

// TestIsValidAgentMessageSourceUUID 消息 uuid 的校验口径（票 64）：空串合
// 法（缺省即旧语义）；否则 1–128 字符且只含字母数字与 : # . _ -。表驱动
// 覆盖记录行形态（<uuid>#N）、提示行固定值与三类违规。
func TestIsValidAgentMessageSourceUUID(t *testing.T) {
	cases := []struct {
		name string
		uuid string
		want bool
	}{
		{"空串缺省即旧语义", "", true},
		{"36 字符记录行 uuid", "3f2504e0-4f89-11d3-9a0c-0305e82c3301", true},
		{"带消息序号后缀", "3f2504e0-4f89-11d3-9a0c-0305e82c3301#2", true},
		{"提示行固定值", "hermes:note:local_window", true},
		{"128 字符恰好到上限", strings.Repeat("a", AgentMessageSourceUUIDMaxLen), true},
		{"129 字符超上限", strings.Repeat("a", AgentMessageSourceUUIDMaxLen+1), false},
		{"含空格", "abc def", false},
		{"含斜杠", "path/to/uuid", false},
		{"含中文", "消息#0", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, IsValidAgentMessageSourceUUID(tc.uuid), "uuid %q", tc.uuid)
		})
	}
}
