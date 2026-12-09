package model

import (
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
