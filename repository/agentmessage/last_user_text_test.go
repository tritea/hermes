package agentmessage_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// TestLastUserMessageText 票 72：取属主会话最近一条真实用户文本消息并解密；
// 工具结果（role=user 的“工具结果：/工具出错：”摘要）、image 与 tool_result
// 内容类型、空白正文都不算；没有则空串；属主条件与其他读取方法一致。
func TestLastUserMessageText(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	base := h.Clock.Now()

	// 空会话：没有用户文本消息 → 空串，不是错误。
	text, err := h.Store.LastUserMessageText(ctx, h.UserA, "sess-a")
	require.NoError(t, err)
	assert.Empty(t, text)

	_, err = h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("第一条提问"), CreatedAt: base},
		{Role: model.AgentMessageRoleAssistant, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("回答"), CreatedAt: base.Add(time.Second)},
		{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("  第二条\n  提问 "), CreatedAt: base.Add(2 * time.Second)},
		{Role: model.AgentMessageRoleAssistant, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("又回答"), CreatedAt: base.Add(3 * time.Second)},
		{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("工具结果：3 个文件"), CreatedAt: base.Add(4 * time.Second)},
		{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("工具出错：boom"), CreatedAt: base.Add(5 * time.Second)},
		{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeImage,
			Text: []byte(`{"placeholder":true}`), CreatedAt: base.Add(6 * time.Second)},
		{Role: model.AgentMessageRoleUser, ContentType: "tool_result",
			Text: []byte("工具结果原始内容"), CreatedAt: base.Add(7 * time.Second)},
	})
	require.NoError(t, err)

	text, err = h.Store.LastUserMessageText(ctx, h.UserA, "sess-a")
	require.NoError(t, err)
	assert.Equal(t, "  第二条\n  提问 ", text,
		"取 seq 最大的真实用户文本消息原文（解密），跳过工具结果、图片与其他内容类型")

	// 空白正文视为没有这条：继续往前找上一条。
	_, err = h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("   \n "), CreatedAt: base.Add(8 * time.Second)},
	})
	require.NoError(t, err)
	text, err = h.Store.LastUserMessageText(ctx, h.UserA, "sess-a")
	require.NoError(t, err)
	assert.Equal(t, "  第二条\n  提问 ", text, "空白正文不遮蔽上一条用户提问")

	// 别人的会话各自取自己的消息，互不串。
	_, err = h.Store.AppendMessages(ctx, h.UserB, "sess-b", []model.AgentMessage{
		{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("别人的提问"), CreatedAt: base.Add(9 * time.Second)},
	})
	require.NoError(t, err)
	text, err = h.Store.LastUserMessageText(ctx, h.UserB, "sess-b")
	require.NoError(t, err)
	assert.Equal(t, "别人的提问", text)

	// 属主隔离：别人的会话与不存在的会话都按 ErrNotFound。
	_, err = h.Store.LastUserMessageText(ctx, h.UserB, "sess-a")
	require.ErrorIs(t, err, model.ErrNotFound)
	_, err = h.Store.LastUserMessageText(ctx, h.UserA, "sess-b")
	require.ErrorIs(t, err, model.ErrNotFound)
	_, err = h.Store.LastUserMessageText(ctx, h.UserA, "ghost")
	require.ErrorIs(t, err, model.ErrNotFound)
}
