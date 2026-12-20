// 票 66 方案 E：本机对话上报登记后的自动只读跟随（AutoFollowFromHook）。
// 覆盖挑代理规则（最后上报的白名单覆盖 cwd 的候选里在线优先、多个在线取
// 清单第一个、离线照建行）、无候选不建行、幂等，以及任何错误只记日志。
// 全部用内存假依赖，不碰网络与数据库。
package agentserver_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/services/agentserver"
)

// multiAgentTokens 是多代理 Token 行的假实现（AgentTokenReader）：按清单
// 顺序返回属主全部有效代理 Token，并支持按 public_id 反查。
type multiAgentTokens struct {
	mu      sync.Mutex
	toks    []model.APIToken
	listErr error
}

func (f *multiAgentTokens) GetAgentTokenByPublicID(_ context.Context, userID, publicID string, _ time.Time) (*model.APIToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, tok := range f.toks {
		if tok.UserID == userID && tok.PublicID == publicID {
			out := tok
			return &out, nil
		}
	}
	return nil, model.ErrNotFound
}

func (f *multiAgentTokens) ListValidAgentTokensByUser(_ context.Context, userID string, _ time.Time) ([]model.APIToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]model.APIToken, 0, len(f.toks))
	for _, tok := range f.toks {
		if tok.UserID == userID {
			out = append(out, tok)
		}
	}
	return out, nil
}

// hookFollowHarness 是自动跟随用例的宿主：内存假仓储 + 可连接多台代理。
type hookFollowHarness struct {
	svc    *agentserver.Service
	repo   *fakeSessionRepo
	tokens *multiAgentTokens
	auth   *fakeTokens
	store  *fakeStore
	feed   *fakeFeed
	conns  map[string]*fakeConn
}

func newHookFollowHarness(t *testing.T, toks ...model.APIToken) *hookFollowHarness {
	t.Helper()
	repo := newFakeSessionRepo()
	repo.purposes[agentToken.ID] = model.APITokenPurposeAgent
	reader := &multiAgentTokens{toks: toks}
	auth := &fakeTokens{byPlain: map[string]model.APIToken{}}
	store := &fakeStore{seqs: map[string]int64{}}
	feed := &fakeFeed{}
	svc := agentserver.New(agentserver.Config{
		Clock:          clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Tokens:         auth,
		Store:          store,
		Feed:           feed,
		Tx:             &fakeTx{},
		Sessions:       repo,
		States:         &fakeStates{},
		AgentTokens:    reader,
		SessionAdmin:   repo,
		AuthTimeout:    2 * time.Second,
		MaxUnauthPerIP: 2,
	})
	return &hookFollowHarness{
		svc: svc, repo: repo, tokens: reader, auth: auth, store: store, feed: feed,
		conns: map[string]*fakeConn{},
	}
}

// connect 在后台起一条连接并完成认证；folders 非空时再上报一次白名单。
func (h *hookFollowHarness) connect(t *testing.T, tok model.APIToken, folders ...string) *fakeConn {
	t.Helper()
	c := newFakeConn()
	plain := "plain-" + tok.ID
	h.auth.byPlain[plain] = tok
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.svc.HandleConnection(ctx, c, func() {})
	}()
	t.Cleanup(func() {
		c.peerClosed()
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("连接处理器没有退出")
		}
	})
	c.push(agentserver.Frame{Type: agentserver.FrameAuth, Token: plain, Proto: 1})
	frames := c.awaitFrames(t, 1)
	require.Equal(t, agentserver.FrameAuthOK, frames[0].Type)
	require.Eventually(t, func() bool {
		return h.svc.Online(tok.ID)
	}, time.Second, 5*time.Millisecond, "认证通过后应已注册")
	if len(folders) > 0 {
		c.push(agentserver.Frame{Type: agentserver.FrameWhitelistAnnounce, Seq: 1,
			Folders: folders, ClaudeVersion: "2.1.91"})
		require.Eventually(t, func() bool {
			ann, ok := h.svc.Announced(tok.ID)
			return ok && len(ann.Folders) == len(folders)
		}, time.Second, 5*time.Millisecond, "白名单上报应已登记")
	}
	h.conns[tok.ID] = c
	return c
}

// seedLocal 播种一条属主为 agentToken.UserID 的本机对话行（hooks 用途）。
func (h *hookFollowHarness) seedLocal(id, cwd string) model.ClaudeSession {
	row := model.ClaudeSession{
		ID: id, UserID: agentToken.UserID, APITokenID: "tok-hooks",
		SessionKey: uuid.NewString(), CWD: cwd, ProjectName: model.ProjectNameFromCWD(cwd),
		State: model.ClaudeSessionStateRunning,
	}
	h.repo.seed(row, model.APITokenPurposeHooks)
	return row
}

// viewOnlyRows 取当前全部 view_only 跟随行。
func (h *hookFollowHarness) viewOnlyRows() []model.ClaudeSession {
	var out []model.ClaudeSession
	for _, row := range h.repo.rowsSnapshot() {
		if row.ViewOnly {
			out = append(out, row)
		}
	}
	return out
}

// awaitFollowFramesOn 等到某条连接上至少出现 want 帧 session.follow。
func awaitFollowFramesOn(t *testing.T, c *fakeConn, want int) []agentserver.Frame {
	t.Helper()
	require.Eventually(t, func() bool {
		return len(followFramesOf(c.snapshot())) >= want
	}, 2*time.Second, 5*time.Millisecond, "应下发至少 %d 帧 session.follow", want)
	return followFramesOf(c.snapshot())
}

var (
	hookOfflineToken = model.APIToken{
		ID: "tok-offline", UserID: "user-1", PublicID: "pub-offline-1",
		Purpose: model.APITokenPurposeAgent,
	}
	hookSecondOnlineToken = model.APIToken{
		ID: "tok-second", UserID: "user-1", PublicID: "pub-second-1",
		Purpose: model.APITokenPurposeAgent,
	}
)

// TestAutoFollowFromHook_PicksOnlineCoveringAgent 两个候选都覆盖 cwd 时优先
// 在线的那个；多个在线取清单里的第一个。跟随行归被选中的代理接入码，帧只
// 发给它。
func TestAutoFollowFromHook_PicksOnlineCoveringAgent(t *testing.T) {
	t.Run("离线在前在线在后", func(t *testing.T) {
		h := newHookFollowHarness(t, hookOfflineToken, agentToken)
		offlineConn := h.connect(t, hookOfflineToken, `C:/work/demo`)
		// 断开后才离线，LastAnnounced 保留最后上报的白名单。
		offlineConn.peerClosed()
		require.Eventually(t, func() bool {
			return !h.svc.Online(hookOfflineToken.ID)
		}, time.Second, 5*time.Millisecond)
		onlineConn := h.connect(t, agentToken, `C:/work/demo`)

		local := h.seedLocal("local-1", `C:/work/demo`)
		h.svc.AutoFollowFromHook(context.Background(), agentToken.UserID,
			"tok-hooks", local.ID, local.SessionKey, local.CWD)

		rows := h.viewOnlyRows()
		require.Len(t, rows, 1, "只建一条跟随行")
		assert.Equal(t, agentToken.ID, rows[0].APITokenID, "挑在线的代理")
		assert.Equal(t, local.ID, rows[0].FollowsSessionID)

		frames := awaitFollowFramesOn(t, onlineConn, 1)
		assert.Equal(t, rows[0].ID, frames[0].SessionRowID)
		assert.Equal(t, local.SessionKey, frames[0].ClaudeSessionID)
		assert.Empty(t, followFramesOf(offlineConn.snapshot()), "离线候选不应收到帧")
	})

	t.Run("多个在线取清单第一个", func(t *testing.T) {
		h := newHookFollowHarness(t, agentToken, hookSecondOnlineToken)
		firstConn := h.connect(t, agentToken, `C:/work/demo`)
		secondConn := h.connect(t, hookSecondOnlineToken, `C:/work/demo`)

		local := h.seedLocal("local-first", `C:/work/demo`)
		h.svc.AutoFollowFromHook(context.Background(), agentToken.UserID,
			"tok-hooks", local.ID, local.SessionKey, local.CWD)

		rows := h.viewOnlyRows()
		require.Len(t, rows, 1)
		assert.Equal(t, agentToken.ID, rows[0].APITokenID, "清单里第一个在线的")
		awaitFollowFramesOn(t, firstConn, 1)
		assert.Empty(t, followFramesOf(secondConn.snapshot()), "其余在线代理不收帧")
	})
}

// TestAutoFollowFromHook_SkipsNonCoveringAgents 候选最后上报的白名单不覆盖
// cwd（或从未上报）时不挑它、不建行、不发帧。
func TestAutoFollowFromHook_SkipsNonCoveringAgents(t *testing.T) {
	h := newHookFollowHarness(t, agentToken, hookSecondOnlineToken)
	firstConn := h.connect(t, agentToken, `C:/work/other`)
	secondConn := h.connect(t, hookSecondOnlineToken) // 从未上报白名单

	local := h.seedLocal("local-out", `C:/work/demo`)
	h.svc.AutoFollowFromHook(context.Background(), agentToken.UserID,
		"tok-hooks", local.ID, local.SessionKey, local.CWD)

	time.Sleep(50 * time.Millisecond)
	assert.Empty(t, h.viewOnlyRows(), "没有覆盖 cwd 的候选就不建行")
	assert.Empty(t, followFramesOf(firstConn.snapshot()))
	assert.Empty(t, followFramesOf(secondConn.snapshot()))
}

// TestAutoFollowFromHook_NoCandidateNoRow 属主没有任何有效代理接入码时什么都
// 不做。
func TestAutoFollowFromHook_NoCandidateNoRow(t *testing.T) {
	h := newHookFollowHarness(t)
	local := h.seedLocal("local-1", `C:/work/demo`)
	h.svc.AutoFollowFromHook(context.Background(), agentToken.UserID,
		"tok-hooks", local.ID, local.SessionKey, local.CWD)
	time.Sleep(50 * time.Millisecond)
	assert.Empty(t, h.viewOnlyRows())
}

// TestAutoFollowFromHook_OfflineCreatesRowNoFrame 唯一候选离线但最后上报的
// 白名单覆盖 cwd：照建跟随行，不发帧。
func TestAutoFollowFromHook_OfflineCreatesRowNoFrame(t *testing.T) {
	h := newHookFollowHarness(t, agentToken)
	conn := h.connect(t, agentToken, `C:/work/demo`)
	conn.peerClosed()
	require.Eventually(t, func() bool {
		return !h.svc.Online(agentToken.ID)
	}, time.Second, 5*time.Millisecond)

	local := h.seedLocal("local-1", `C:/work/demo`)
	h.svc.AutoFollowFromHook(context.Background(), agentToken.UserID,
		"tok-hooks", local.ID, local.SessionKey, local.CWD)

	rows := h.viewOnlyRows()
	require.Len(t, rows, 1, "离线照建跟随行")
	assert.Equal(t, agentToken.ID, rows[0].APITokenID)
	assert.Equal(t, local.ID, rows[0].FollowsSessionID)
	assert.Empty(t, followFramesOf(conn.snapshot()), "离线不发帧")
}

// TestAutoFollowFromHook_Idempotent 每个核心事件都会调用一次：同一本机行三
// 次调用只建一条跟随行，在线时每次重发同一跟随行的 session.follow。
func TestAutoFollowFromHook_Idempotent(t *testing.T) {
	h := newHookFollowHarness(t, agentToken)
	conn := h.connect(t, agentToken, `C:/work/demo`)
	local := h.seedLocal("local-1", `C:/work/demo`)

	for i := 0; i < 3; i++ {
		h.svc.AutoFollowFromHook(context.Background(), agentToken.UserID,
			"tok-hooks", local.ID, local.SessionKey, local.CWD)
	}

	rows := h.viewOnlyRows()
	require.Len(t, rows, 1, "同一本机行只建一条跟随行")
	frames := awaitFollowFramesOn(t, conn, 3)
	for i, f := range frames[:3] {
		assert.Equal(t, rows[0].ID, f.SessionRowID, "第 %d 帧指向同一跟随行", i+1)
	}
}

// TestAutoFollowFromHook_SwallowsErrors 任何错误只记日志、不返回错误、不建
// 行不发声：本机行不属该用户，或代理清单查询失败。
func TestAutoFollowFromHook_SwallowsErrors(t *testing.T) {
	t.Run("本机行不属该用户", func(t *testing.T) {
		h := newHookFollowHarness(t, agentToken)
		conn := h.connect(t, agentToken, `C:/work/demo`)
		foreign := model.ClaudeSession{
			ID: "local-foreign", UserID: "someone-else", APITokenID: "tok-hooks",
			SessionKey: uuid.NewString(), CWD: `C:/work/demo`,
			State: model.ClaudeSessionStateRunning,
		}
		h.repo.seed(foreign, model.APITokenPurposeHooks)

		h.svc.AutoFollowFromHook(context.Background(), agentToken.UserID,
			"tok-hooks", foreign.ID, foreign.SessionKey, foreign.CWD)

		assert.Empty(t, h.viewOnlyRows(), "错误被吞掉，不建行")
		assert.Empty(t, followFramesOf(conn.snapshot()))
	})

	t.Run("代理清单查询失败", func(t *testing.T) {
		h := newHookFollowHarness(t, agentToken)
		conn := h.connect(t, agentToken, `C:/work/demo`)
		local := h.seedLocal("local-1", `C:/work/demo`)
		h.svc.AutoFollowFromHook(context.Background(), agentToken.UserID,
			"tok-hooks", local.ID, local.SessionKey, local.CWD)
		// 第一次成功建行；让清单查询在第二次失败，确认失败被吞掉。
		before := len(h.viewOnlyRows())
		require.Equal(t, 1, before)
		awaitFollowFramesOn(t, conn, 1) // 等第一帧由写循环落进快照
		h.tokens.mu.Lock()
		h.tokens.listErr = errors.New("db down")
		h.tokens.mu.Unlock()
		h.svc.AutoFollowFromHook(context.Background(), agentToken.UserID,
			"tok-hooks", local.ID, local.SessionKey, local.CWD)
		assert.Len(t, h.viewOnlyRows(), before)
		time.Sleep(50 * time.Millisecond)
		assert.Len(t, followFramesOf(conn.snapshot()), 1, "查询失败不再下发新帧")
	})
}
