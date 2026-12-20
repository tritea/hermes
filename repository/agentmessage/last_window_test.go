package agentmessage_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// TestLastLocalWindowAt 票 68：返回最近一条 origin=local_window 消息的
// created_at；没有回 nil；只认属主的会话行。
func TestLastLocalWindowAt(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	base := h.Clock.Now()

	// 没有本机窗口消息时返回 nil。
	got, err := h.Store.LastLocalWindowAt(ctx, h.UserA, "sess-a")
	require.NoError(t, err)
	assert.Nil(t, got)

	msgs := []model.AgentMessage{
		{ID: uuid.NewString(), Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("实时"), Origin: "", CreatedAt: base.Add(time.Minute)},
		{ID: uuid.NewString(), Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("旧的本机窗口"), Origin: model.AgentMessageOriginLocalWindow, CreatedAt: base.Add(2 * time.Minute)},
		{ID: uuid.NewString(), Role: model.AgentMessageRoleAssistant, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("新的本机窗口"), Origin: model.AgentMessageOriginLocalWindow, CreatedAt: base.Add(5 * time.Minute)},
	}
	_, err = h.Store.AppendMessages(ctx, h.UserA, "sess-a", msgs)
	require.NoError(t, err)

	got, err = h.Store.LastLocalWindowAt(ctx, h.UserA, "sess-a")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.True(t, got.Equal(base.Add(5*time.Minute)), "取最近一条 local_window 的 created_at")

	// 别的属主看不到（按会话行属主条件返回 ErrNotFound）。
	_, err = h.Store.LastLocalWindowAt(ctx, h.UserB, "sess-a")
	assert.ErrorIs(t, err, model.ErrNotFound)
}
