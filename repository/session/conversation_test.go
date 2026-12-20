package session_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// mkConversationToken 播种一条 Token 行（查询按 purpose JOIN api_tokens）。
func (h *harness) mkConversationToken(t *testing.T, userID, purpose string) string {
	t.Helper()
	id := newID()
	require.NoError(t, h.DB.Create(&model.APIToken{
		ID: id, UserID: userID, Name: purpose, PublicID: publicID(),
		SecretHash: []byte("hash"), Purpose: purpose, CreatedAt: h.Clock.Now(),
	}).Error)
	return id
}

// seedConversationRow 播种一条会话行并返回副本。
func (h *harness) seedConversationRow(t *testing.T, row model.ClaudeSession) *model.ClaudeSession {
	t.Helper()
	now := h.Clock.Now()
	if row.State == "" {
		row.State = model.ClaudeSessionStateIdle
	}
	if row.FirstSeenAt.IsZero() {
		row.FirstSeenAt = now
	}
	if row.CreatedAt.IsZero() {
		row.CreatedAt = now
	}
	require.NoError(t, h.DB.Create(&row).Error)
	out := row
	return &out
}

// TestListWebRowsByToken 票 68：只回该属主该代理 Token 名下 agent_id 为空的
// 网页行（含只读跟随行）；子代理行、别的 Token 与别的属主不出现。
func TestListWebRowsByToken(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	agentTok := h.mkConversationToken(t, h.UserID, model.APITokenPurposeAgent)
	otherTok := h.mkConversationToken(t, h.UserID, model.APITokenPurposeAgent)
	otherUser := newID()
	otherUserTok := h.mkConversationToken(t, otherUser, model.APITokenPurposeAgent)

	normal := h.seedConversationRow(t, model.ClaudeSession{
		ID: "web-normal", UserID: h.UserID, APITokenID: agentTok, SessionKey: "k1",
		CWD: "/work/demo", State: model.ClaudeSessionStateRunning,
	})
	viewOnly := h.seedConversationRow(t, model.ClaudeSession{
		ID: "web-view", UserID: h.UserID, APITokenID: agentTok, SessionKey: "k2",
		CWD: "/work/demo", ViewOnly: true, State: model.ClaudeSessionStateEnded,
	})
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "subagent", UserID: h.UserID, APITokenID: agentTok, SessionKey: "k3",
		AgentID: "agent-7", CWD: "/work/demo",
	})
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "other-token", UserID: h.UserID, APITokenID: otherTok, SessionKey: "k1", CWD: "/work/demo",
	})
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "other-user", UserID: otherUser, APITokenID: otherUserTok, SessionKey: "k1", CWD: "/work/demo",
	})

	rows, err := h.Store.ListWebRowsByToken(ctx, h.UserID, agentTok)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	ids := []string{rows[0].ID, rows[1].ID}
	assert.ElementsMatch(t, []string{normal.ID, viewOnly.ID}, ids, "不含子代理、别的 Token 与别的属主")
}

// TestListHookRowsLinkedToToken 票 68：只回被该 Token 网页行
// follows_session_id 指向的 hooks 主行。
func TestListHookRowsLinkedToToken(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	agentTok := h.mkConversationToken(t, h.UserID, model.APITokenPurposeAgent)
	hooksTok := h.mkConversationToken(t, h.UserID, model.APITokenPurposeHooks)
	otherTok := h.mkConversationToken(t, h.UserID, model.APITokenPurposeAgent)
	otherUser := newID()
	otherUserAgentTok := h.mkConversationToken(t, otherUser, model.APITokenPurposeAgent)
	otherUserHooksTok := h.mkConversationToken(t, otherUser, model.APITokenPurposeHooks)

	linked := h.seedConversationRow(t, model.ClaudeSession{
		ID: "local-linked", UserID: h.UserID, APITokenID: hooksTok, SessionKey: "k1", CWD: "/work/demo",
	})
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "local-unlinked", UserID: h.UserID, APITokenID: hooksTok, SessionKey: "k2", CWD: "/work/demo",
	})
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "local-subagent", UserID: h.UserID, APITokenID: hooksTok, SessionKey: "k3",
		AgentID: "agent-1", CWD: "/work/demo",
	})
	// 该 Token 的网页行指向 local-linked；另一 Token 的指向 local-unlinked。
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "web-follow", UserID: h.UserID, APITokenID: agentTok, SessionKey: "k1",
		FollowsSessionID: linked.ID, ViewOnly: true, State: model.ClaudeSessionStateEnded,
	})
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "web-other", UserID: h.UserID, APITokenID: otherTok, SessionKey: "k2",
		FollowsSessionID: "local-unlinked", ViewOnly: true, State: model.ClaudeSessionStateEnded,
	})
	// 别的属主：同会话键与同目录，跨用户不该串到 A。
	otherLocal := h.seedConversationRow(t, model.ClaudeSession{
		ID: "local-other-user", UserID: otherUser, APITokenID: otherUserHooksTok,
		SessionKey: "k1", CWD: "/work/demo",
	})
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "web-other-user", UserID: otherUser, APITokenID: otherUserAgentTok, SessionKey: "k1",
		FollowsSessionID: otherLocal.ID, ViewOnly: true, State: model.ClaudeSessionStateEnded,
	})

	rows, err := h.Store.ListHookRowsLinkedToToken(ctx, h.UserID, agentTok)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, linked.ID, rows[0].ID, "跨用户与本用户的其它 Token 都不混入")

	// 用 A 的 Token ID 去查 B 的属主范围也拿不到任何行。
	rows, err = h.Store.ListHookRowsLinkedToToken(ctx, h.UserID, otherUserAgentTok)
	require.NoError(t, err)
	assert.Empty(t, rows, "别的属主的网页行指向的本机行不出现在 A 的结果里")
}

// TestListUnlinkedHookRows 票 68：只回没有任何跟随行指向的 hooks 主行。
func TestListUnlinkedHookRows(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	hooksTok := h.mkConversationToken(t, h.UserID, model.APITokenPurposeHooks)
	agentTok := h.mkConversationToken(t, h.UserID, model.APITokenPurposeAgent)

	unlinked := h.seedConversationRow(t, model.ClaudeSession{
		ID: "local-free", UserID: h.UserID, APITokenID: hooksTok, SessionKey: "k1",
		CWD: "/work/demo", LastEventAt: timePtr(h.Clock.Now()),
	})
	pointed := h.seedConversationRow(t, model.ClaudeSession{
		ID: "local-pointed", UserID: h.UserID, APITokenID: hooksTok, SessionKey: "k2", CWD: "/work/demo",
	})
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "local-subagent", UserID: h.UserID, APITokenID: hooksTok, SessionKey: "k3",
		AgentID: "agent-1", CWD: "/work/demo",
	})
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "web-follow", UserID: h.UserID, APITokenID: agentTok, SessionKey: "k2",
		FollowsSessionID: pointed.ID, ViewOnly: true, State: model.ClaudeSessionStateEnded,
	})

	rows, err := h.Store.ListUnlinkedHookRows(ctx, h.UserID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, unlinked.ID, rows[0].ID, "已有关联与被指向的行都不列出，子代理主行不算")

	// 跨用户：别的属主的无链接主行不出现；别的属主的跟随行指向本属主的
	// 本机行不影响本属主的“已链接”判定（子查询带 user_id）。
	otherUser := newID()
	otherHooksTok := h.mkConversationToken(t, otherUser, model.APITokenPurposeHooks)
	otherAgentTok := h.mkConversationToken(t, otherUser, model.APITokenPurposeAgent)
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "local-other-free", UserID: otherUser, APITokenID: otherHooksTok, SessionKey: "k9", CWD: "/work/demo",
	})
	crossPointed := h.seedConversationRow(t, model.ClaudeSession{
		ID: "local-cross-pointed", UserID: h.UserID, APITokenID: hooksTok, SessionKey: "k10", CWD: "/work/demo",
	})
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "web-cross-pointer", UserID: otherUser, APITokenID: otherAgentTok, SessionKey: "k10",
		FollowsSessionID: crossPointed.ID, ViewOnly: true, State: model.ClaudeSessionStateEnded,
	})
	rows, err = h.Store.ListUnlinkedHookRows(ctx, h.UserID)
	require.NoError(t, err)
	var ids []string
	for i := range rows {
		ids = append(ids, rows[i].ID)
	}
	assert.ElementsMatch(t, []string{unlinked.ID, crossPointed.ID}, ids,
		"别的属主的行不出现；跨属主跟随指针不把本属主的行算成已链接")

	rows, err = h.Store.ListUnlinkedHookRows(ctx, otherUser)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "local-other-free", rows[0].ID)
}

// TestListHookSubAgentRows 票 68 审查第 9 条：子代理行只回本属主 hooks
// 用途、agent_id 非空的行；跨用户与主行不混入。
func TestListHookSubAgentRows(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	hooksTok := h.mkConversationToken(t, h.UserID, model.APITokenPurposeHooks)
	agentTok := h.mkConversationToken(t, h.UserID, model.APITokenPurposeAgent)
	otherUser := newID()
	otherHooksTok := h.mkConversationToken(t, otherUser, model.APITokenPurposeHooks)

	mine := h.seedConversationRow(t, model.ClaudeSession{
		ID: "sub-mine", UserID: h.UserID, APITokenID: hooksTok, SessionKey: "k1",
		AgentID: "agent-1", CWD: "/work/demo",
	})
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "main-mine", UserID: h.UserID, APITokenID: hooksTok, SessionKey: "k1", CWD: "/work/demo",
	})
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "web-mine", UserID: h.UserID, APITokenID: agentTok, SessionKey: "k2",
		AgentID: "agent-2", CWD: "/work/demo",
	})
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "sub-other", UserID: otherUser, APITokenID: otherHooksTok, SessionKey: "k1",
		AgentID: "agent-3", CWD: "/work/demo",
	})

	rows, err := h.Store.ListHookSubAgentRows(ctx, h.UserID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, mine.ID, rows[0].ID, "只回本属主 hooks 用途的子代理行")
}

// TestListHookMainRowsAndFollowRows_CrossUser 票 68 审查第 4、9 条：统一
// 归属用的两个查询都按属主隔离（同会话键、同目录字符串的跨用户行不混入）。
func TestListHookMainRowsAndFollowRows_CrossUser(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	hooksTok := h.mkConversationToken(t, h.UserID, model.APITokenPurposeHooks)
	agentTok := h.mkConversationToken(t, h.UserID, model.APITokenPurposeAgent)
	otherUser := newID()
	otherHooksTok := h.mkConversationToken(t, otherUser, model.APITokenPurposeHooks)
	otherAgentTok := h.mkConversationToken(t, otherUser, model.APITokenPurposeAgent)

	mineLocal := h.seedConversationRow(t, model.ClaudeSession{
		ID: "main-a", UserID: h.UserID, APITokenID: hooksTok, SessionKey: "same-key", CWD: "/work/demo",
	})
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "web-follow-a", UserID: h.UserID, APITokenID: agentTok, SessionKey: "same-key",
		FollowsSessionID: mineLocal.ID, ViewOnly: true, State: model.ClaudeSessionStateEnded,
	})
	otherLocal := h.seedConversationRow(t, model.ClaudeSession{
		ID: "main-b", UserID: otherUser, APITokenID: otherHooksTok, SessionKey: "same-key", CWD: "/work/demo",
	})
	h.seedConversationRow(t, model.ClaudeSession{
		ID: "web-follow-b", UserID: otherUser, APITokenID: otherAgentTok, SessionKey: "same-key",
		FollowsSessionID: otherLocal.ID, ViewOnly: true, State: model.ClaudeSessionStateEnded,
	})

	mainRows, err := h.Store.ListHookMainRows(ctx, h.UserID)
	require.NoError(t, err)
	require.Len(t, mainRows, 1)
	assert.Equal(t, "main-a", mainRows[0].ID)

	followRows, err := h.Store.ListFollowRowsByUser(ctx, h.UserID)
	require.NoError(t, err)
	require.Len(t, followRows, 1)
	assert.Equal(t, "web-follow-a", followRows[0].ID)
}

// TestGet_Conversation_GetWebRowOfLocal 票 68：按 follows_session_id 取本机行
// 的网页行（含已接管保留指向的行）；没有与别的属主返回 ErrNotFound。
func TestGet_Conversation_GetWebRowOfLocal(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	agentTok := h.mkConversationToken(t, h.UserID, model.APITokenPurposeAgent)
	hooksTok := h.mkConversationToken(t, h.UserID, model.APITokenPurposeHooks)
	local := h.seedConversationRow(t, model.ClaudeSession{
		ID: "local-1", UserID: h.UserID, APITokenID: hooksTok, SessionKey: "k1", CWD: "/work/demo",
	})
	web := h.seedConversationRow(t, model.ClaudeSession{
		ID: "web-1", UserID: h.UserID, APITokenID: agentTok, SessionKey: "k1",
		FollowsSessionID: local.ID, ViewOnly: false, State: model.ClaudeSessionStateIdle,
	})

	got, err := h.Store.GetWebRowOfLocal(ctx, h.UserID, local.ID)
	require.NoError(t, err)
	assert.Equal(t, web.ID, got.ID, "已接管（view_only=false、保留指向）的行也算网页行")

	_, err = h.Store.GetWebRowOfLocal(ctx, h.UserID, "local-missing")
	assert.ErrorIs(t, err, model.ErrNotFound)
	_, err = h.Store.GetWebRowOfLocal(ctx, newID(), local.ID)
	assert.ErrorIs(t, err, model.ErrNotFound, "别的属主看不到")
}

func timePtr(t time.Time) *time.Time { return &t }
