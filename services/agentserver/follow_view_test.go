// 只读跟随（票 65，spec 决策 79）的服务器侧用例：两种入口（本机行 / 电脑
// 条目）建只读跟随行并下发 session.follow；离线照建行不发热；幂等与同键既有
// 远程行复用；拒绝矩阵（非 hooks 行、非法键或空目录、目录不在白名单、二选一
// 不成立）。全部用内存假依赖，不碰网络与数据库。
package agentserver_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services/agentserver"
)

// followFramesOf 从帧快照里筛出 session.follow。
func followFramesOf(frames []agentserver.Frame) []agentserver.Frame {
	out := make([]agentserver.Frame, 0, len(frames))
	for _, f := range frames {
		if f.Type == agentserver.FrameSessionFollow {
			out = append(out, f)
		}
	}
	return out
}

// awaitFollowFrames 等到至少 want 帧 session.follow 并返回它们。
func awaitFollowFrames(t *testing.T, h *remoteHarness, want int) []agentserver.Frame {
	t.Helper()
	require.Eventually(t, func() bool {
		return len(followFramesOf(h.conn.snapshot())) >= want
	}, 2*time.Second, 5*time.Millisecond, "应下发至少 %d 帧 session.follow", want)
	return followFramesOf(h.conn.snapshot())
}

// seedLocalHookRow 播种一条本机对话行（hooks 用途 Token）。
func seedLocalHookRow(h *remoteHarness, id, sessionKey, cwd, title string) model.ClaudeSession {
	row := model.ClaudeSession{
		ID: id, UserID: agentToken.UserID, APITokenID: "tok-hooks",
		SessionKey: sessionKey, CWD: cwd, ProjectName: model.ProjectNameFromCWD(cwd),
		Title: title, State: model.ClaudeSessionStateRunning,
	}
	h.repo.seed(row, model.APITokenPurposeHooks)
	return row
}

func countViewOnlyRows(h *remoteHarness) int {
	n := 0
	for _, row := range h.repo.rowsSnapshot() {
		if row.ViewOnly {
			n++
		}
	}
	return n
}

// TestFollowLocalSession_LocalRowCreatesRowAndSendsFrame 本机行入口：复制本机
// 行的会话键/目录/项目名/标题，建 view_only=true、state=ended、带
// follows_session_id 的跟随行并下发 session.follow（无消息 → import_history）。
func TestFollowLocalSession_LocalRowCreatesRowAndSendsFrame(t *testing.T) {
	h := newRemoteHarness(t)
	localKey := uuid.NewString()
	local := seedLocalHookRow(h, "local-1", localKey, `C:/work/demo`, "本机标题")
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	res, err := h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID,
		agentserver.FollowInput{LocalSessionID: local.ID})
	require.NoError(t, err)
	assert.True(t, res.Online)
	require.NotEmpty(t, res.FollowRowID)
	assert.NotEqual(t, local.ID, res.FollowRowID)

	frames := awaitFollowFrames(t, h, 1)
	f := frames[0]
	assert.Equal(t, res.FollowRowID, f.SessionRowID, "帧指向跟随行")
	assert.Equal(t, localKey, f.ClaudeSessionID, "帧带原本机行的会话键")
	assert.Equal(t, local.CWD, f.Cwd)
	assert.True(t, f.ImportHistory, "跟随行上没有消息 → import_history=true")
	assert.True(t, f.Unspawned, "只读跟随行从未起过进程")

	row, ok := h.repo.rowByID(res.FollowRowID)
	require.True(t, ok)
	assert.Equal(t, agentToken.ID, row.APITokenID, "归远程助手接入码")
	assert.Empty(t, row.AgentID, "代理托管行不记 agent_id")
	assert.Equal(t, model.ClaudeSessionStateEnded, row.State, "建行即已结束")
	require.NotNil(t, row.EndedAt)
	assert.True(t, row.CreatedAt.Equal(*row.EndedAt), "ended_at=建行时刻")
	assert.True(t, row.ViewOnly, "view_only=true")
	assert.Equal(t, local.ID, row.FollowsSessionID, "指向原本机行")
	assert.Equal(t, local.SessionKey, row.SessionKey)
	assert.Equal(t, local.CWD, row.CWD)
	assert.Equal(t, local.ProjectName, row.ProjectName)
	assert.Equal(t, local.Title, row.Title)

	// 行上已有消息后再调（幂等重发）：同一跟随行、import_history=false。
	h.store.mu.Lock()
	h.store.hasMsgs = map[string]bool{agentToken.UserID + "\x00" + res.FollowRowID: true}
	h.store.mu.Unlock()
	res2, err := h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID,
		agentserver.FollowInput{LocalSessionID: local.ID})
	require.NoError(t, err)
	assert.Equal(t, res.FollowRowID, res2.FollowRowID)
	frames = awaitFollowFrames(t, h, 2)
	assert.False(t, frames[1].ImportHistory, "跟随行已有消息 → 不再回填")
}

// TestFollowLocalSession_ComputerEntryCreatesRowWithoutLink 电脑条目入口：目录
// 与键取自请求，project_name 是 cwd 末段，无本机行指向。
func TestFollowLocalSession_ComputerEntryCreatesRowWithoutLink(t *testing.T) {
	h := newRemoteHarness(t)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	key := uuid.NewString()
	cwd := `C:/work/demo/sub`
	res, err := h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID,
		agentserver.FollowInput{SessionKey: key, CWD: cwd})
	require.NoError(t, err)
	assert.True(t, res.Online)
	require.NotEmpty(t, res.FollowRowID)

	frames := awaitFollowFrames(t, h, 1)
	assert.Equal(t, res.FollowRowID, frames[0].SessionRowID)
	assert.Equal(t, key, frames[0].ClaudeSessionID)
	assert.Equal(t, cwd, frames[0].Cwd)
	assert.True(t, frames[0].ImportHistory)

	row, ok := h.repo.rowByID(res.FollowRowID)
	require.True(t, ok)
	assert.True(t, row.ViewOnly)
	assert.Empty(t, row.FollowsSessionID, "电脑条目没有本机行")
	assert.Equal(t, key, row.SessionKey)
	assert.Equal(t, cwd, row.CWD)
	assert.Equal(t, "sub", row.ProjectName, "project_name 为 cwd 末段")
	assert.Empty(t, row.Title)
	assert.Equal(t, model.ClaudeSessionStateEnded, row.State)
}

// TestFollowLocalSession_IdempotentBothModes 两种入口重复调用都回同一跟随行，
// 只建一行；在线时每次都重发 session.follow。
func TestFollowLocalSession_IdempotentBothModes(t *testing.T) {
	t.Run("本机行", func(t *testing.T) {
		h := newRemoteHarness(t)
		local := seedLocalHookRow(h, "local-1", uuid.NewString(), `C:/work/demo`, "标题")
		h.connect(t)
		h.announce(t, `C:/work/demo`)

		in := agentserver.FollowInput{LocalSessionID: local.ID}
		first, err := h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID, in)
		require.NoError(t, err)
		second, err := h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID, in)
		require.NoError(t, err)
		assert.Equal(t, first.FollowRowID, second.FollowRowID)
		assert.Equal(t, 1, countViewOnlyRows(h), "同一本机行只建一条跟随行")
		frames := awaitFollowFrames(t, h, 2)
		assert.Equal(t, frames[0].SessionRowID, frames[1].SessionRowID, "每次重发同一跟随行")
	})

	t.Run("电脑条目", func(t *testing.T) {
		h := newRemoteHarness(t)
		h.connect(t)
		h.announce(t, `C:/work/demo`)

		in := agentserver.FollowInput{SessionKey: uuid.NewString(), CWD: `C:/work/demo`}
		first, err := h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID, in)
		require.NoError(t, err)
		second, err := h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID, in)
		require.NoError(t, err)
		assert.Equal(t, first.FollowRowID, second.FollowRowID)
		assert.Equal(t, 1, countViewOnlyRows(h))
		awaitFollowFrames(t, h, 2)
	})
}

// TestFollowLocalSession_OfflineCreatesRowNoFrame 代理离线：照建跟随行、不发
// 帧、回 online=false。
func TestFollowLocalSession_OfflineCreatesRowNoFrame(t *testing.T) {
	h := newRemoteHarness(t)
	local := seedLocalHookRow(h, "local-1", uuid.NewString(), `C:/work/demo`, "标题")

	res, err := h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID,
		agentserver.FollowInput{LocalSessionID: local.ID})
	require.NoError(t, err)
	assert.False(t, res.Online)
	require.NotEmpty(t, res.FollowRowID)
	row, ok := h.repo.rowByID(res.FollowRowID)
	require.True(t, ok)
	assert.True(t, row.ViewOnly)
	assert.Equal(t, local.ID, row.FollowsSessionID)
	assert.Empty(t, followFramesOf(h.conn.snapshot()), "离线不发帧")

	// 电脑条目离线同样建行不发热。
	key := uuid.NewString()
	res2, err := h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID,
		agentserver.FollowInput{SessionKey: key, CWD: `C:/work/demo`})
	require.NoError(t, err)
	assert.False(t, res2.Online)
	require.NotEmpty(t, res2.FollowRowID)
	row2, ok := h.repo.rowByID(res2.FollowRowID)
	require.True(t, ok)
	assert.Empty(t, row2.FollowsSessionID)
	assert.Empty(t, followFramesOf(h.conn.snapshot()))
}

// TestFollowLocalSession_NotAllowed409 代理在线但目录不在当前上报白名单：409
// agent_offline，不发帧。
func TestFollowLocalSession_NotAllowed409(t *testing.T) {
	h := newRemoteHarness(t)
	local := seedLocalHookRow(h, "local-out", uuid.NewString(), `C:/elsewhere`, "标题")
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	_, err := h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID,
		agentserver.FollowInput{LocalSessionID: local.ID})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeAgentOffline, codeOfErr(t, err))

	_, err = h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID,
		agentserver.FollowInput{SessionKey: uuid.NewString(), CWD: `C:/elsewhere`})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeAgentOffline, codeOfErr(t, err))
	assert.Empty(t, followFramesOf(h.conn.snapshot()), "白名单外不得下发跟随帧")
	assert.Zero(t, countViewOnlyRows(h), "先预检白名单，不通过不建行")
}

// TestFollowLocalSession_RejectsNonHookRow local_session_id 指向非本机对话
// （Token 用途不是 hooks）：409 conflict，不建跟随行。
// TestFollowLocalSession_RejectsSubAgentRow 票 68 审查第 8 条：子代理行
// （agent_id 非空）不能按本机对话跟随——409 conflict 白话，不建行不发帧。
func TestFollowLocalSession_RejectsSubAgentRow(t *testing.T) {
	h := newRemoteHarness(t)
	localKey := uuid.NewString()
	sub := model.ClaudeSession{
		ID: "local-sub", UserID: agentToken.UserID, APITokenID: "tok-hooks",
		SessionKey: localKey, AgentID: "agent-sub-1", CWD: `C:/work/demo`,
		ProjectName: "demo", State: model.ClaudeSessionStateRunning,
	}
	h.repo.seed(sub, model.APITokenPurposeHooks)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	_, err := h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID,
		agentserver.FollowInput{LocalSessionID: sub.ID})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
	assert.Contains(t, err.Error(), "子代理")
	assert.Zero(t, countViewOnlyRows(h), "子代理行不建跟随行")
}

func TestFollowLocalSession_RejectsNonHookRow(t *testing.T) {
	h := newRemoteHarness(t)
	h.repo.seed(model.ClaudeSession{
		ID: "row-agent", UserID: agentToken.UserID, APITokenID: "tok-other-agent",
		SessionKey: uuid.NewString(), CWD: `C:/work/demo`, State: model.ClaudeSessionStateEnded,
	}, model.APITokenPurposeAgent)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	_, err := h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID,
		agentserver.FollowInput{LocalSessionID: "row-agent"})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
	assert.Zero(t, countViewOnlyRows(h), "拒绝路径不建跟随行")
}

// TestFollowLocalSession_RejectsBadKeyOrEmptyCWD 会话键非 UUID、cwd 为空或空白：
// 409 conflict，不建行。
func TestFollowLocalSession_RejectsBadKeyOrEmptyCWD(t *testing.T) {
	h := newRemoteHarness(t)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	badInputs := []agentserver.FollowInput{
		{SessionKey: "not-a-uuid", CWD: `C:/work/demo`},
		{SessionKey: uuid.NewString(), CWD: ""},
		{SessionKey: uuid.NewString(), CWD: "   "},
	}
	for _, in := range badInputs {
		_, err := h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID, in)
		require.Error(t, err, "输入 %+v 应被拒", in)
		assert.Equal(t, 409, statusOfErr(t, err))
		assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
	}
	// 本机行的会话键不是 UUID 同样 409。
	local := seedLocalHookRow(h, "local-bad-key", "not-a-uuid", `C:/work/demo`, "")
	_, err := h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID,
		agentserver.FollowInput{LocalSessionID: local.ID})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
	assert.Zero(t, countViewOnlyRows(h))
}

// TestFollowLocalSession_SameKeyAgentRowReusedUnchanged 同键在本代理下已有非
// view_only 的行（票 65 前接管留下的）：不建新行、不改它，直接对它下发
// session.follow 并回它的 ID。
func TestFollowLocalSession_SameKeyAgentRowReusedUnchanged(t *testing.T) {
	h := newRemoteHarness(t)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	key := uuid.NewString()
	h.repo.seed(model.ClaudeSession{
		ID: "row-existing", UserID: agentToken.UserID, APITokenID: agentToken.ID,
		SessionKey: key, CWD: `C:/work/demo`, Title: "既有标题",
		State: model.ClaudeSessionStateEnded, ViewOnly: false, FollowsSessionID: "local-x",
	}, model.APITokenPurposeAgent)
	h.store.mu.Lock()
	h.store.hasMsgs = map[string]bool{agentToken.UserID + "\x00" + "row-existing": true}
	h.store.mu.Unlock()

	res, err := h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID,
		agentserver.FollowInput{SessionKey: key, CWD: `C:/work/demo`})
	require.NoError(t, err)
	assert.True(t, res.Online)
	assert.Equal(t, "row-existing", res.FollowRowID, "回既有远程行的 ID")

	frames := awaitFollowFrames(t, h, 1)
	assert.Equal(t, "row-existing", frames[0].SessionRowID)
	assert.Equal(t, key, frames[0].ClaudeSessionID)
	assert.False(t, frames[0].ImportHistory, "既有行已有消息")

	row, ok := h.repo.rowByID("row-existing")
	require.True(t, ok)
	assert.False(t, row.ViewOnly, "既有远程行不改")
	assert.Equal(t, "既有标题", row.Title, "标题不改")
	assert.Equal(t, "local-x", row.FollowsSessionID)
	assert.Len(t, h.repo.rowsSnapshot(), 1, "不另建跟随行")
}

// TestFollowLocalSession_EitherOr400 两种定位都给或都不给：400 validation_failed。
func TestFollowLocalSession_EitherOr400(t *testing.T) {
	h := newRemoteHarness(t)
	ctx := context.Background()

	cases := []agentserver.FollowInput{
		{LocalSessionID: "local-1", SessionKey: uuid.NewString(), CWD: `C:/work/demo`},
		{},
	}
	for _, in := range cases {
		_, err := h.svc.FollowLocalSession(ctx, agentToken.UserID, agentToken.PublicID, in)
		require.Error(t, err, "输入 %+v 应被拒", in)
		assert.Equal(t, 400, statusOfErr(t, err))
		assert.Equal(t, model.CodeValidationFailed, codeOfErr(t, err))
	}
	assert.Empty(t, h.repo.rowsSnapshot(), "400 不落行")
}

// TestFollowLocalSession_RejectsLongCWD 票 65 审查：电脑条目的 cwd 超过列宽
// 512 个字符回 409 conflict 且不建行；恰好 512 照常建行。
func TestFollowLocalSession_RejectsLongCWD(t *testing.T) {
	t.Run("513 字符拒绝", func(t *testing.T) {
		h := newRemoteHarness(t)
		_, err := h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID,
			agentserver.FollowInput{SessionKey: uuid.NewString(), CWD: strings.Repeat("a", 513)})
		require.Error(t, err)
		assert.Equal(t, 409, statusOfErr(t, err))
		assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
		assert.Empty(t, h.repo.rowsSnapshot(), "超长目录不建行")
	})
	t.Run("512 字符允许", func(t *testing.T) {
		h := newRemoteHarness(t)
		res, err := h.svc.FollowLocalSession(context.Background(), agentToken.UserID, agentToken.PublicID,
			agentserver.FollowInput{SessionKey: uuid.NewString(), CWD: strings.Repeat("a", 512)})
		require.NoError(t, err)
		assert.False(t, res.Online)
		require.NotEmpty(t, res.FollowRowID)
	})
}

// TestFollowLocalSession_AppendTouchesViewOnlyLastEventAt 票 65 审查：
// messages.append 成功落库后刷新只读跟随行的 last_event_at（无关联跟随行
// 按最后一次同步 30 天后清理）；非只读行不动。
func TestFollowLocalSession_AppendTouchesViewOnlyLastEventAt(t *testing.T) {
	h := newRemoteHarness(t)
	h.connect(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	older := base.Add(-time.Hour)

	view := model.ClaudeSession{
		ID: "row-view-touch", UserID: agentToken.UserID, APITokenID: agentToken.ID,
		SessionKey: uuid.NewString(), CWD: `C:/work/demo`, State: model.ClaudeSessionStateEnded,
		ViewOnly: true, FirstSeenAt: base, CreatedAt: base,
	}
	normal := model.ClaudeSession{
		ID: "row-normal-touch", UserID: agentToken.UserID, APITokenID: agentToken.ID,
		SessionKey: uuid.NewString(), CWD: `C:/work/demo`, State: model.ClaudeSessionStateRunning,
		LastEventAt: &older, FirstSeenAt: base, CreatedAt: base,
	}
	h.repo.mu.Lock()
	h.repo.rows[view.ID] = view
	h.repo.rows[normal.ID] = normal
	h.repo.mu.Unlock()

	h.conn.push(agentserver.Frame{Type: agentserver.FrameMessagesAppend, Seq: 1,
		ClaudeSessionID: view.ID,
		Messages: []agentserver.IncomingMessage{{
			Role: model.AgentMessageRoleAssistant, ContentType: model.AgentMessageContentTypeText, Text: "新内容",
		}}})
	require.Eventually(t, func() bool {
		row, ok := h.repo.rowByID(view.ID)
		return ok && row.LastEventAt != nil
	}, 2*time.Second, 5*time.Millisecond, "只读行应刷新 last_event_at")
	touched, _ := h.repo.rowByID(view.ID)
	assert.True(t, touched.LastEventAt.Equal(base), "last_event_at 为落库时刻")

	h.conn.push(agentserver.Frame{Type: agentserver.FrameMessagesAppend, Seq: 2,
		ClaudeSessionID: normal.ID,
		Messages: []agentserver.IncomingMessage{{
			Role: model.AgentMessageRoleAssistant, ContentType: model.AgentMessageContentTypeText, Text: "普通行",
		}}})
	require.Eventually(t, func() bool { return h.store.callCount() == 2 }, 2*time.Second, 5*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	untouched, _ := h.repo.rowByID(normal.ID)
	require.NotNil(t, untouched.LastEventAt)
	assert.True(t, untouched.LastEventAt.Equal(older), "非只读行不刷新 last_event_at")
}
