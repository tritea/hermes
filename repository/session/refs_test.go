// refs_test.go：批量会话标识摘要查询的仓储用例（票 03）——一条 IN 查询、
// 属主条件（ADR-0006）、缺失的 ID 不在返回里。
package session_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// TestGetSessionRefsByIDs 批量取属主的会话标识摘要：取值来自会话行、
// 别人的会话行查不到、不存在的 ID 静默缺席（调用方按空块处理）。
func TestGetSessionRefsByIDs(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	tokenID := newID()

	main, _, err := h.Store.UpsertClaudeSessionByKey(ctx, h.freshSession(tokenID, "sess-notice-a1b2c3d4", ""), h.runPatch())
	require.NoError(t, err)
	sub, _, err := h.Store.UpsertClaudeSessionByKey(ctx,
		h.freshSession(tokenID, "sess-notice-a1b2c3d4", "agent-99w1x2y3"), h.runPatch())
	require.NoError(t, err)

	// 别的用户也有一条同名会话：属主条件必须把它挡在结果外。
	other := start(t)
	otherMain, _, err := other.Store.UpsertClaudeSessionByKey(ctx,
		other.freshSession(newID(), "sess-notice-a1b2c3d4", ""), other.runPatch())
	require.NoError(t, err)

	refs, err := h.Store.GetSessionRefsByIDs(ctx, h.UserID,
		[]string{main.ID, sub.ID, otherMain.ID, "no-such-row"})
	require.NoError(t, err)
	require.Len(t, refs, 2, "只回属主自己的会话行")

	assert.Equal(t, model.SessionRef{
		ID: main.ID, DisplayName: "hermes-spike", ShortKey: "c3d4", SubAgent: false,
	}, refs[main.ID], "主会话：展示名回退项目名、短标识取 session_key 末 4 位")
	assert.Equal(t, model.SessionRef{
		ID: sub.ID, DisplayName: "hermes-spike", ShortKey: "x2y3", SubAgent: true,
	}, refs[sub.ID], "子代理行：短标识取 agent_id 末 4 位、SubAgent 为真")
	_, hasOther := refs[otherMain.ID]
	assert.False(t, hasOther, "别人的会话行不能出现在结果里")

	// 空 ID 列表不发查询，直接回空 map。
	empty, err := h.Store.GetSessionRefsByIDs(ctx, h.UserID, nil)
	require.NoError(t, err)
	assert.Empty(t, empty)
}
