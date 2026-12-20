// 跟随（票 64，spec 决策 71）的服务器侧用例：认证通过后为该接入码名下
// cwd 非空的每个对话行各发一帧 session.follow——auth_ok 在首、seq 连续、
// import_history 按“行上没有消息”判定；依赖缺省或查询失败不发帧、连接不
// 受影响。全部用内存假依赖，不碰网络与数据库。
package agentserver_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/services/agentserver"
)

// followHarness 在宿主上补 follow 的依赖：既是读取又是管理的会话行假仓储
// 与假消息仓储。
type followHarness struct {
	*harness
	repo  *fakeSessionRepo
	store *fakeStore
}

// seedRow 播种一行本 Token 的会话行（cwd 为空时它不入 follow 清单）。
func (h *followHarness) seedRow(rowID, sessionKey, cwd string, at time.Time) model.ClaudeSession {
	row := model.ClaudeSession{
		ID:          rowID,
		UserID:      agentToken.UserID,
		APITokenID:  agentToken.ID,
		SessionKey:  sessionKey,
		CWD:         cwd,
		State:       model.ClaudeSessionStateIdle,
		FirstSeenAt: at,
		CreatedAt:   at,
	}
	h.repo.mu.Lock()
	h.repo.rows[rowID] = row
	h.repo.mu.Unlock()
	return row
}

func newFollowHarness(t *testing.T) *followHarness {
	t.Helper()
	repo := newFakeSessionRepo()
	repo.purposes[agentToken.ID] = model.APITokenPurposeAgent
	tok := agentToken
	tokens := &fakeTokens{byPlain: map[string]model.APIToken{"plain-ok": agentToken}}
	store := &fakeStore{seqs: map[string]int64{}, presence: map[string]bool{}}
	feed := &fakeFeed{}
	svc := agentserver.New(agentserver.Config{
		Clock:          clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Tokens:         tokens,
		Store:          store,
		Feed:           feed,
		Tx:             &fakeTx{},
		AgentTokens:    &fakeAgentTokens{tok: &tok},
		SessionAdmin:   repo,
		AuthTimeout:    2 * time.Second,
		MaxUnauthPerIP: 2,
	})
	return &followHarness{
		harness: &harness{svc: svc, conn: newFakeConn(), tokens: tokens, store: store, feed: feed},
		repo:    repo,
		store:   store,
	}
}

func TestHandleConnection_FollowFramesAfterAuthOK(t *testing.T) {
	h := newFollowHarness(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	h.seedRow("row-new", "key-new", `C:/work/new`, base)
	h.seedRow("row-old", "key-old", `C:/work/old`, base.Add(-time.Hour))
	h.seedRow("row-nocwd", "key-nocwd", "", base.Add(-2*time.Hour))
	// row-old 无消息 → import_history=true；row-new 有消息 → 不带标记。
	h.store.mu.Lock()
	h.store.presence[agentToken.UserID+"\x00"+"row-new"] = true
	h.store.mu.Unlock()

	h.run(t)
	h.conn.push(agentserver.Frame{Type: agentserver.FrameAuth, Token: "plain-ok", Proto: 1})

	frames := h.conn.awaitFrames(t, 3)
	assert.Equal(t, agentserver.FrameAuthOK, frames[0].Type, "auth_ok 恒在首")
	require.Equal(t, agentserver.FrameSessionFollow, frames[1].Type)
	assert.Equal(t, int64(2), frames[1].Seq)
	assert.Equal(t, "row-old", frames[1].SessionRowID, "按 created_at 升序")
	assert.Equal(t, "key-old", frames[1].ClaudeSessionID)
	assert.Equal(t, `C:/work/old`, frames[1].Cwd)
	assert.True(t, frames[1].ImportHistory, "行上没有消息 → import_history=true")

	require.Equal(t, agentserver.FrameSessionFollow, frames[2].Type)
	assert.Equal(t, int64(3), frames[2].Seq)
	assert.Equal(t, "row-new", frames[2].SessionRowID)
	assert.False(t, frames[2].ImportHistory, "行上已有消息 → 不带标记")

	// 无 cwd 的行不入清单：恰好两帧 follow。
	assert.Len(t, frames, 3)
}

func TestHandleConnection_NoFollowWhenDepsMissing(t *testing.T) {
	// 最小装配（没有 SessionAdmin）：不发 follow，连接照常工作。
	h := newHarness(t)
	h.connect(t)
	frames := h.conn.snapshot()
	require.NotEmpty(t, frames)
	assert.Equal(t, agentserver.FrameAuthOK, frames[0].Type)
	assert.Equal(t, 1, len(frames), "依赖缺省时认证回执之外不发任何帧")

	// 连接仍可用：一条 messages.append 正常落库。
	h.conn.push(agentserver.Frame{Type: agentserver.FrameMessagesAppend, Seq: 1,
		ClaudeSessionID: "sess-a",
		Messages: []agentserver.IncomingMessage{{
			Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: "照常工作", UUID: "u1#0",
		}}})
	require.Eventually(t, func() bool { return h.store.callCount() == 1 }, time.Second, 5*time.Millisecond)
}

func TestHandleConnection_FollowQueryFailureDoesNotClose(t *testing.T) {
	h := newFollowHarness(t)
	h.repo.mu.Lock()
	h.repo.errListRows = errors.New("db down")
	h.repo.mu.Unlock()

	h.run(t)
	h.conn.push(agentserver.Frame{Type: agentserver.FrameAuth, Token: "plain-ok", Proto: 1})
	frames := h.conn.awaitFrames(t, 1)
	assert.Equal(t, agentserver.FrameAuthOK, frames[0].Type, "查询失败只发认证回执")

	// 连接不断开、帧循环照常：一条 messages.append 正常落库。
	h.conn.push(agentserver.Frame{Type: agentserver.FrameMessagesAppend, Seq: 1,
		ClaudeSessionID: "sess-a",
		Messages: []agentserver.IncomingMessage{{
			Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: "查询失败后照常",
		}}})
	require.Eventually(t, func() bool { return h.store.callCount() == 1 }, time.Second, 5*time.Millisecond)
	closed, _ := h.conn.closedWith()
	assert.False(t, closed, "follow 查询失败不得断开连接")
}

// TestHandleConnection_FollowFrameMarksViewOnlyRowUnspawned 连接时下发的
// session.follow（票 65）：只读跟随行从未起过进程，帧上带 unspawned——代理
// 据此不套用退出宽限与观察期，新写入直接上传（否则“看进展”后的头两分钟
// 内要 20 多秒才出现）。普通行不带。
func TestHandleConnection_FollowFrameMarksViewOnlyRowUnspawned(t *testing.T) {
	h := newFollowHarness(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	view := h.seedRow("row-view", "key-view", `C:/work/view`, base)
	view.ViewOnly = true
	h.repo.mu.Lock()
	h.repo.rows["row-view"] = view
	h.repo.mu.Unlock()
	h.seedRow("row-normal", "key-normal", `C:/work/normal`, base.Add(-time.Hour))

	h.run(t)
	h.conn.push(agentserver.Frame{Type: agentserver.FrameAuth, Token: "plain-ok", Proto: 1})

	frames := h.conn.awaitFrames(t, 3)
	unspawned := map[string]bool{}
	for _, f := range frames {
		if f.Type == agentserver.FrameSessionFollow {
			unspawned[f.SessionRowID] = f.Unspawned
		}
	}
	assert.True(t, unspawned["row-view"], "只读跟随行从未起过进程")
	assert.False(t, unspawned["row-normal"], "普通行不带 unspawned")
}
