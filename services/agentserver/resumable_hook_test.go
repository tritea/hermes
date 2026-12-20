// 可续开列表的 conversation_id 标注与离线快照（票 68 §2.2）：不再剔除
// hook 用途有行的键，改为每条标注它属于哪条对话（规范行 ID）；成功扫描
// 写内存快照，代理离线时回最后一次快照（stale=true、scanned_at 是那次
// 时刻），没有快照仍 409。
package agentserver_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// seedConversationRow 在假仓储里播种一条会话行（带 Token 用途）。
func (h *remoteHarness) seedConversationRow(row model.ClaudeSession, purpose string) {
	now := time.Now()
	if row.UserID == "" {
		row.UserID = agentToken.UserID
	}
	if row.State == "" {
		row.State = model.ClaudeSessionStateIdle
	}
	if row.FirstSeenAt.IsZero() {
		row.FirstSeenAt = now
	}
	if row.CreatedAt.IsZero() {
		row.CreatedAt = now
	}
	h.repo.seed(row, purpose)
}

// resumableClient 在一条已认证连接上按次序发起可续开查询（维护请求 ID
// 去重与入站 seq）。
type resumableClient struct {
	h       *remoteHarness
	nextSeq int64
	seen    map[string]bool
}

func newResumableClient(h *remoteHarness) *resumableClient {
	return &resumableClient{h: h, nextSeq: 2, seen: map[string]bool{}}
}

// query 发起一次在线查询并应答报告，返回完整结果（含 stale/scanned_at）。
func (c *resumableClient) query(t *testing.T, folder string, offset, limit int, subtree bool,
	items []agentserver.ResumableSession, total int) (agentserver.ResumableOutcome, error) {
	t.Helper()
	type outcome struct {
		out agentserver.ResumableOutcome
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		out, err := c.h.svc.ResumableSessionsWithMeta(context.Background(), agentToken.UserID,
			agentToken.PublicID, folder, offset, limit, subtree)
		done <- outcome{out, err}
	}()

	// 等服务端下发一条新的 resumable.query（按 request_id 认出本次）。
	deadline := time.Now().Add(2 * time.Second)
	var query agentserver.Frame
	for time.Now().Before(deadline) {
		for _, f := range c.h.conn.snapshot() {
			if f.Type == agentserver.FrameResumableQuery && f.RequestID != "" && !c.seen[f.RequestID] {
				query = f
				break
			}
		}
		if query.RequestID != "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	require.NotEmpty(t, query.RequestID, "应下发 resumable.query")
	c.seen[query.RequestID] = true

	report := agentserver.Frame{
		Type: agentserver.FrameResumableReport, Seq: c.nextSeq, RequestID: query.RequestID,
		Resumables: items, Total: total,
	}
	c.nextSeq++
	c.h.conn.push(report)

	select {
	case got := <-done:
		return got.out, got.err
	case <-time.After(3 * time.Second):
		t.Fatal("可续开查询未返回")
		return agentserver.ResumableOutcome{}, nil
	}
}

// TestResumableSessions_AnnotatesConversationID 扫描三条（有跟随行、只有
// 本机行、无行）→ conversation_id 分别是跟随行、本机行、空；不再剔除任何
// 条目，total 保持扫描总数。
func TestResumableSessions_AnnotatesConversationID(t *testing.T) {
	h := newRemoteHarness(t)
	h.seedConversationRow(model.ClaudeSession{
		ID: "local-follow", APITokenID: "tok-hooks", SessionKey: "follow-sid",
		CWD: `C:/work/demo`, State: model.ClaudeSessionStateRunning,
	}, model.APITokenPurposeHooks)
	h.seedConversationRow(model.ClaudeSession{
		ID: "web-follow", APITokenID: agentToken.ID, SessionKey: "follow-sid",
		CWD: `C:/work/demo`, ViewOnly: true, FollowsSessionID: "local-follow",
		State: model.ClaudeSessionStateEnded,
	}, model.APITokenPurposeAgent)
	h.seedConversationRow(model.ClaudeSession{
		ID: "local-only", APITokenID: "tok-hooks", SessionKey: "local-sid",
		CWD: `C:/work/demo`, State: model.ClaudeSessionStateRunning,
	}, model.APITokenPurposeHooks)
	h.seedConversationRow(model.ClaudeSession{
		ID: "local-outside", APITokenID: "tok-hooks", SessionKey: "outside-sid",
		CWD: `C:/elsewhere`, State: model.ClaudeSessionStateRunning,
	}, model.APITokenPurposeHooks)

	h.connect(t)
	h.announce(t, `C:/work/demo`)
	c := newResumableClient(h)

	items := []agentserver.ResumableSession{
		{SessionID: "follow-sid", Folder: `C:/work/demo`},
		{SessionID: "local-sid", Folder: `C:/work/demo`},
		{SessionID: "outside-sid", Folder: `C:/work/demo`},
		{SessionID: "ghost-sid", Folder: `C:/work/demo`},
	}
	out, err := c.query(t, `C:/work/demo`, 0, 50, true, items, 4)
	require.NoError(t, err)
	assert.Equal(t, 4, out.Total, "不再剔除 hook 键，total 不再下调")
	require.Len(t, out.Items, 4, "保持原顺序、不剔除")

	assert.Equal(t, "follow-sid", out.Items[0].SessionID)
	assert.Equal(t, "web-follow", out.Items[0].ConversationID, "有跟随行 → 跟随行 ID")
	assert.False(t, out.Items[0].Interactive, "代理托管行 interactive=false")
	assert.Equal(t, "local-sid", out.Items[1].SessionID)
	assert.Equal(t, "local-only", out.Items[1].ConversationID, "只有本机行且目录被覆盖 → 本机行 ID")
	assert.Equal(t, "outside-sid", out.Items[2].SessionID)
	assert.Empty(t, out.Items[2].ConversationID, "目录不被覆盖且无跟随行 → 没有对话")
	assert.Equal(t, "ghost-sid", out.Items[3].SessionID)
	assert.Empty(t, out.Items[3].ConversationID, "没有任何行 → 只在电脑上（null）")
	assert.True(t, out.Items[3].Interactive)
	assert.False(t, out.Stale, "在线扫描 stale=false")
	assert.NotEmpty(t, out.Items[0].ScannedAt)
}

// TestResolveConversationIDs_Pre65TakeoverMatchesSessionKey 票 68 §6.1：存量
// 接管行（网页行 follows_session_id 为空）按同会话键匹配本机行归并。
func TestResolveConversationIDs_Pre65TakeoverMatchesSessionKey(t *testing.T) {
	h := newRemoteHarness(t)
	h.seedConversationRow(model.ClaudeSession{
		ID: "web-taken-over", APITokenID: agentToken.ID, SessionKey: "old-sid",
		CWD: `C:/work/demo`, ViewOnly: false, State: model.ClaudeSessionStateIdle,
	}, model.APITokenPurposeAgent)
	h.seedConversationRow(model.ClaudeSession{
		ID: "local-old", APITokenID: "tok-hooks", SessionKey: "old-sid",
		CWD: `C:/work/demo`, State: model.ClaudeSessionStateIdle,
	}, model.APITokenPurposeHooks)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	c := newResumableClient(h)

	out, err := c.query(t, `C:/work/demo`, 0, 50, true,
		[]agentserver.ResumableSession{{SessionID: "old-sid", Folder: `C:/work/demo`}}, 1)
	require.NoError(t, err)
	require.Len(t, out.Items, 1)
	assert.Equal(t, "web-taken-over", out.Items[0].ConversationID, "同键网页行优先为规范行")
}

// TestResolveConversationIDs_CrossUserIsolation 票 68 审查第 9 条：别的属主
// 同会话键、同目录字符串的行与跟踪指针都不参与本属主的规范行解析。
func TestResolveConversationIDs_CrossUserIsolation(t *testing.T) {
	h := newRemoteHarness(t)
	const otherUser = "user-2"
	h.seedConversationRow(model.ClaudeSession{
		ID: "local-a", APITokenID: "tok-hooks", SessionKey: "shared-sid",
		CWD: `C:/work/demo`, State: model.ClaudeSessionStateRunning,
	}, model.APITokenPurposeHooks)
	// 别的属主同键同目录的本机行与网页行（同 Token ID 但属主不同也不该串）。
	h.seedConversationRow(model.ClaudeSession{
		ID: "other-local", UserID: otherUser, APITokenID: "tok-hooks-b", SessionKey: "other-only-sid",
		CWD: `C:/work/demo`, State: model.ClaudeSessionStateRunning,
	}, model.APITokenPurposeHooks)
	h.seedConversationRow(model.ClaudeSession{
		ID: "other-web", UserID: otherUser, APITokenID: agentToken.ID, SessionKey: "other-only-sid",
		CWD: `C:/work/demo`, State: model.ClaudeSessionStateIdle,
	}, model.APITokenPurposeAgent)
	// 别的属主的跟随行指向本属主的本机行：不参与本属主的最新指针选择。
	h.seedConversationRow(model.ClaudeSession{
		ID: "other-follow-to-a", UserID: otherUser, APITokenID: agentToken.ID,
		SessionKey: "shared-sid", FollowsSessionID: "local-a", ViewOnly: true,
		State: model.ClaudeSessionStateEnded,
	}, model.APITokenPurposeAgent)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	c := newResumableClient(h)

	out, err := c.query(t, `C:/work/demo`, 0, 50, true, []agentserver.ResumableSession{
		{SessionID: "shared-sid", Folder: `C:/work/demo`},
		{SessionID: "other-only-sid", Folder: `C:/work/demo`},
	}, 2)
	require.NoError(t, err)
	require.Len(t, out.Items, 2)
	assert.Equal(t, "local-a", out.Items[0].ConversationID, "本属主行按本属主归属解析，不受别的属主指针影响")
	assert.Empty(t, out.Items[1].ConversationID, "别的属主的行不串进本属主的 conversation_id")
}

// TestResumableSessions_OfflineReturnsLastSnapshot 在线扫描一次 → 离线 → 回
// 最后一次快照：200、stale=true、scanned_at 是上次时刻。
func TestResumableSessions_OfflineReturnsLastSnapshot(t *testing.T) {
	h := newRemoteHarness(t)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	c := newResumableClient(h)

	items := []agentserver.ResumableSession{
		{SessionID: "sid-1", DisplayName: "一", Folder: `C:/work/demo`},
		{SessionID: "sid-2", DisplayName: "二", Folder: `C:/work/demo`},
	}
	online, err := c.query(t, `C:/work/demo`, 0, 50, true, items, 2)
	require.NoError(t, err)
	require.False(t, online.Stale)
	require.Len(t, online.Items, 2)

	// 模拟代理离线。
	h.conn.peerClosed()
	require.Eventually(t, func() bool { return !h.svc.Online(agentToken.ID) },
		2*time.Second, 5*time.Millisecond, "代理应已离线")

	offline, err := h.svc.ResumableSessionsWithMeta(context.Background(), agentToken.UserID,
		agentToken.PublicID, `C:/work/demo`, 0, 50, true)
	require.NoError(t, err, "离线时回最后一次快照")
	assert.True(t, offline.Stale, "快照标记 stale")
	assert.Equal(t, 2, offline.Total)
	assert.Equal(t, online.ScannedAt.UTC().Format(time.RFC3339), offline.ScannedAt.UTC().Format(time.RFC3339),
		"scanned_at 是上次扫描时刻")
	require.Len(t, offline.Items, 2)
	assert.Equal(t, "sid-1", offline.Items[0].SessionID)
	assert.True(t, offline.Items[0].Stale)
	assert.Equal(t, offline.ScannedAt.UTC().Format(time.RFC3339), offline.Items[0].ScannedAt)
}

// TestResumableSessions_OfflineSnapshotRequiresSamePageParams 票 68 审查第 2
// 条：快照按 tokenID|folder|subtree|offset|limit 存该页；离线请求参数不完全
// 一致时按没有快照处理（409），参数一致才回 200 stale=true。
func TestResumableSessions_OfflineSnapshotRequiresSamePageParams(t *testing.T) {
	h := newRemoteHarness(t)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	c := newResumableClient(h)
	items := []agentserver.ResumableSession{
		{SessionID: "sid-1", DisplayName: "一", Folder: `C:/work/demo`},
	}
	online, err := c.query(t, `C:/work/demo`, 0, 50, true, items, 1)
	require.NoError(t, err)
	require.False(t, online.Stale)

	h.conn.peerClosed()
	require.Eventually(t, func() bool { return !h.svc.Online(agentToken.ID) },
		2*time.Second, 5*time.Millisecond, "代理应已离线")

	// 不同 offset 与不同 limit 都不会回放别的页。
	for _, req := range []struct{ offset, limit int }{{50, 50}, {0, 20}} {
		_, err := h.svc.ResumableSessionsWithMeta(context.Background(), agentToken.UserID,
			agentToken.PublicID, `C:/work/demo`, req.offset, req.limit, true)
		require.Error(t, err, "offset=%d limit=%d 没有同参数快照", req.offset, req.limit)
		assert.Equal(t, http.StatusConflict, errStatusCode(t, err))
	}

	// 参数完全一致才回 200 stale=true。
	same, err := h.svc.ResumableSessionsWithMeta(context.Background(), agentToken.UserID,
		agentToken.PublicID, `C:/work/demo`, 0, 50, true)
	require.NoError(t, err)
	assert.True(t, same.Stale)
	require.Len(t, same.Items, 1)
	assert.Equal(t, "sid-1", same.Items[0].SessionID)
}

// TestResumableSessions_OfflineSnapshotRechecksWhitelist 票 68 审查第 7 条：
// 离线回放前用该令牌最后上报的白名单再确认目录仍在允许范围里；不在则按
// 没有快照 409。
func TestResumableSessions_OfflineSnapshotRechecksWhitelist(t *testing.T) {
	h := newRemoteHarness(t)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	c := newResumableClient(h)
	_, err := c.query(t, `C:/work/demo`, 0, 50, true,
		[]agentserver.ResumableSession{{SessionID: "sid-1", Folder: `C:/work/demo`}}, 1)
	require.NoError(t, err)

	// 同一连接重报白名单（原目录不再在允许范围里），再离线。
	h.conn.push(agentserver.Frame{Type: agentserver.FrameWhitelistAnnounce, Seq: 3,
		Folders: []string{`C:/work/other`}, ClaudeVersion: "2.1.91"})
	require.Eventually(t, func() bool {
		ann, ok := h.svc.Announced(agentToken.ID)
		return ok && len(ann.Folders) == 1 && ann.Folders[0] == `C:/work/other`
	}, 2*time.Second, 5*time.Millisecond, "新白名单应已登记")
	h.conn.peerClosed()
	require.Eventually(t, func() bool { return !h.svc.Online(agentToken.ID) },
		2*time.Second, 5*time.Millisecond, "代理应已离线")

	_, err = h.svc.ResumableSessionsWithMeta(context.Background(), agentToken.UserID,
		agentToken.PublicID, `C:/work/demo`, 0, 50, true)
	require.Error(t, err)
	assert.Equal(t, http.StatusConflict, errStatusCode(t, err))
	assert.Equal(t, model.CodeAgentOffline, codeOfErr(t, err))
}

// TestResumableSessions_DropSnapshotsOnTokenRevoke 票 68 审查第 7 条：撤销
// 接入码时清理该令牌的扫描快照。
func TestResumableSessions_DropSnapshotsOnTokenRevoke(t *testing.T) {
	h := newRemoteHarness(t)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	c := newResumableClient(h)
	_, err := c.query(t, `C:/work/demo`, 0, 50, true,
		[]agentserver.ResumableSession{{SessionID: "sid-1", Folder: `C:/work/demo`}}, 1)
	require.NoError(t, err)

	h.svc.DropResumableSnapshots(agentToken.ID)
	h.conn.peerClosed()
	require.Eventually(t, func() bool { return !h.svc.Online(agentToken.ID) },
		2*time.Second, 5*time.Millisecond, "代理应已离线")

	_, err = h.svc.ResumableSessionsWithMeta(context.Background(), agentToken.UserID,
		agentToken.PublicID, `C:/work/demo`, 0, 50, true)
	require.Error(t, err, "撤销后快照已被清理")
	assert.Equal(t, http.StatusConflict, errStatusCode(t, err))
}

// TestResumableSessions_OfflineWithoutSnapshot409 离线且没有该（助手、目录、
// subtree）的快照：仍回 409 agent_offline。
func TestResumableSessions_OfflineWithoutSnapshot409(t *testing.T) {
	h := newRemoteHarness(t)
	_, err := h.svc.ResumableSessionsWithMeta(context.Background(), agentToken.UserID,
		agentToken.PublicID, `C:/work/demo`, 0, 50, true)
	require.Error(t, err)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, http.StatusConflict, e.Status)
	assert.Equal(t, model.CodeAgentOffline, e.Code)
}

// TestResumableSessions_SnapshotEvictsOldest 内存快照保留最近 20 个目录：
// 第 21 个目录把最旧的淘汰，离线时最旧的 409、最新的仍 200。
func TestResumableSessions_SnapshotEvictsOldest(t *testing.T) {
	h := newRemoteHarness(t)
	folders := make([]string, 21)
	for i := range folders {
		folders[i] = fmt.Sprintf(`C:/dir%02d`, i)
	}
	h.connect(t)
	h.announce(t, folders...)
	c := newResumableClient(h)

	for i, folder := range folders {
		out, err := c.query(t, folder, 0, 50, true,
			[]agentserver.ResumableSession{{SessionID: fmt.Sprintf("sid-%02d", i), Folder: folder}}, 1)
		require.NoError(t, err, folder)
		require.Len(t, out.Items, 1)
	}
	h.conn.peerClosed()
	require.Eventually(t, func() bool { return !h.svc.Online(agentToken.ID) },
		2*time.Second, 5*time.Millisecond, "代理应已离线")

	_, err := h.svc.ResumableSessionsWithMeta(context.Background(), agentToken.UserID,
		agentToken.PublicID, folders[0], 0, 50, true)
	require.Error(t, err, "最旧的目录快照已被淘汰")
	assert.Equal(t, http.StatusConflict, errStatusCode(t, err))

	newest, err := h.svc.ResumableSessionsWithMeta(context.Background(), agentToken.UserID,
		agentToken.PublicID, folders[20], 0, 50, true)
	require.NoError(t, err)
	assert.True(t, newest.Stale)
	require.Len(t, newest.Items, 1)
	assert.Equal(t, "sid-20", newest.Items[0].SessionID)
}

// errStatusCode 取服务错误的 HTTP 状态码。
func errStatusCode(t *testing.T, err error) int {
	t.Helper()
	var e *services.Error
	require.ErrorAs(t, err, &e)
	return e.Status
}
