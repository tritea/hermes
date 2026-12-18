// 会话键归属查询的用例（票 47，spec 决策 53）：AgentSessionKeysOwned 与
// HookSessionKeysOwned 同形、按 Token 用途分流——可续开列表据此把 hook
// 会话（终端里跑的 Claude Code）从“聊天”候选里剔除。
package session_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// seedToken 落一条指定属主与用途的 Token 行。
func (h *harness) seedToken(t *testing.T, userID, purpose string) string {
	t.Helper()
	id := newID()
	require.NoError(t, h.DB.Create(&model.APIToken{
		ID: id, UserID: userID, Name: purpose, PublicID: publicID(),
		SecretHash: []byte("hash"), Purpose: purpose, CreatedAt: h.Clock.Now(),
	}).Error)
	return id
}

// publicID 生成 16 字符的 public_id：先去掉 UUID 的连字符再截——
// 直接截 UUIDv7 字符串的前 16 位只含 1 个随机十六进制位（其余是时间戳
// 与版本位），同一毫秒内连建几个 Token 会有约 1/16 的概率撞唯一索引，
// 让测试随机失败。
func publicID() string {
	return strings.ReplaceAll(newID(), "-", "")[:16]
}

// seedSessionKey 落一条带 claude 会话键的会话行。
func (h *harness) seedSessionKey(t *testing.T, userID, tokenID, sessionKey string) {
	t.Helper()
	row := h.freshSession(tokenID, sessionKey, "agent-"+newID()[:8])
	row.UserID = userID
	require.NoError(t, h.DB.Create(row).Error)
}

// TestHookSessionKeysOwned ①：只认 purpose=hooks 的会话行、只认本属主；
// 空输入返回空集。
func TestHookSessionKeysOwned(t *testing.T) {
	h := start(t)
	hookTok := h.seedToken(t, h.UserID, model.APITokenPurposeHooks)
	agentTok := h.seedToken(t, h.UserID, model.APITokenPurposeAgent)
	otherUser := newID()
	otherHookTok := h.seedToken(t, otherUser, model.APITokenPurposeHooks)

	h.seedSessionKey(t, h.UserID, hookTok, "hook-sid")
	h.seedSessionKey(t, h.UserID, agentTok, "agent-sid")
	h.seedSessionKey(t, otherUser, otherHookTok, "other-hook-sid")

	got, err := h.Store.HookSessionKeysOwned(context.Background(), h.UserID,
		[]string{"hook-sid", "agent-sid", "other-hook-sid", "ghost"})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"hook-sid": true}, got,
		"只认本属主的 hook 用途会话行")

	empty, err := h.Store.HookSessionKeysOwned(context.Background(), h.UserID, nil)
	require.NoError(t, err)
	assert.Empty(t, empty)

	// agent 用途的同形查询行为不变（票 05b 的既有语义）。
	agentKeys, err := h.Store.AgentSessionKeysOwned(context.Background(), h.UserID,
		[]string{"hook-sid", "agent-sid"})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"agent-sid": true}, agentKeys)
}
