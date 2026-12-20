// 票 65（不接管就能看）代理侧补测试：代理侧零产品代码改动，本文件钉住
// “只登记跟随条目、从未起过进程”的三条行为——尾部同步与之后的本机窗口
// 写入、首拍记退出时刻并在退出宽限后进入直传模式、接管守卫仍按 mtime
// 60 秒拦且不占并发名额。
package main

import (
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/clock"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// TestFollow_OnlyEntrySyncsTailAndUploadsLocalWrites 只登记跟随条目、不起
// 进程：session.follow（import_history=true）经同步 worker 的 syncFollowEntry
// 上传记录尾部 3 条（不带 origin、每条带 `<行uuid>#0`、监视器起点等于文件
// 大小）；之后本机窗口追加 1 行，走未知行的观察期后作为本机窗口写入上传
// （带 origin=local_window 与 uuid）。全程会话表为空、无错误帧。
func TestFollow_OnlyEntrySyncsTailAndUploadsLocalWrites(t *testing.T) {
	start := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	fake := clock.NewFake(start)
	const (
		probation = 15 * time.Second
		exitGrace = time.Hour
	)
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Clock = fake
		c.Security.TranscriptWatchInterval = watchInterval
		c.WatchForeignGrace = time.Millisecond
		c.WatchForeignProbation = probation
		c.WatchExitGrace = exitGrace
	})
	folder := startOf(m)
	sid := uuid.NewString()
	const rowID = "row-view-sync"
	lineUUIDs := []string{uuid.NewString(), uuid.NewString(), uuid.NewString()}
	texts := []string{"历史一", "历史二", "历史三"}
	appendLines(t, m, folder, sid,
		userLine(sid, lineUUIDs[0], "2026-12-20T10:00:00Z", texts[0]),
		userLine(sid, lineUUIDs[1], "2026-12-20T10:00:05Z", texts[1]),
		userLine(sid, lineUUIDs[2], "2026-12-20T10:00:10Z", texts[2]),
	)
	info, err := os.Stat(m.transcriptPath(folder, sid))
	require.NoError(t, err)
	size := info.Size()

	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionFollow, SessionRowID: rowID,
		ClaudeSessionID: sid, Cwd: folder, ImportHistory: true,
	})
	entry, ok := m.follow[rowID]
	require.True(t, ok, "session.follow 只登记条目")
	require.Len(t, m.followSyncs, 1, "新条目排进同步队列")
	require.Equal(t, 0, m.Count(), "只登记跟随条目、不起进程")

	// 同步 worker 在测试管理器里不自动启动：手动出队消化，与生产同一路径。
	m.syncFollowEntry(<-m.followSyncs)

	msgs := appendsOf(up.snapshot())
	require.Len(t, msgs, 3, "尾部同步上传记录里的 3 条")
	for i, msg := range msgs {
		assert.Equal(t, "user", msg.Role)
		assert.Equal(t, texts[i], msg.Text)
		assert.Empty(t, msg.Origin, "import_history 的首次同步不带 origin")
		assert.Equal(t, lineUUIDs[i]+"#0", msg.UUID, "每条带 <行uuid>#0 幂等键")
	}
	m.mu.Lock()
	watcher := entry.w
	m.mu.Unlock()
	require.NotNil(t, watcher, "同步成功后起监视器")
	assert.Equal(t, size, watcher.offset, "监视器起点等于文件大小")
	assert.Equal(t, 0, m.Count(), "同步后会话表仍为空")

	// 追加 1 行本机窗口写入：先进入观察期（挂起），推时钟过观察期后浮出
	// 为外部行上传。
	writeUUID := uuid.NewString()
	appendLines(t, m, folder, sid,
		userLine(sid, writeUUID, "2026-12-20T10:01:00Z", "本机窗口追加的一行"))
	require.Eventually(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return entry.pending == 1
	}, 5*time.Second, 5*time.Millisecond, "监视器首拍应把未知行挂起观察")
	assert.Empty(t, foreignUploads(up.snapshot()), "观察期内不得上传")

	fake.Advance(probation + time.Second)
	require.Eventually(t, func() bool {
		return len(foreignUploads(up.snapshot())) >= 1
	}, 5*time.Second, 5*time.Millisecond, "观察期过后应作为本机窗口写入上传")
	require.Eventually(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return entry.pending == 0
	}, 5*time.Second, 5*time.Millisecond, "观察期结束后挂起行数应归零")
	time.Sleep(3 * watchInterval)
	foreign := foreignUploads(up.snapshot())
	require.Len(t, foreign, 1, "追加的 1 行只上传一次")
	assert.Equal(t, "本机窗口追加的一行", foreign[0].Text)
	assert.Equal(t, agentserver.MessageOriginLocalWindow, foreign[0].Origin)
	assert.Equal(t, writeUUID+"#0", foreign[0].UUID, "带 <行uuid>#0 幂等键")

	assert.Equal(t, 0, m.Count(), "全程会话表为空")
	for _, f := range up.snapshot() {
		assert.NotEqual(t, agentserver.FrameError, f.Type, "只登记跟随条目不得回错误帧")
	}
}

// TestFollow_OnlyEntryGoesDirectAfterGrace 从未起过进程的条目走生产路径：
// HandleCommand(session.follow) → syncFollowEntry → startWatcherAt 起监视器；
// 监视器首拍 rebind 记下“进程已退出”的时刻（exitAt 非零）；时钟越过退出
// 宽限后 directMode 为真，追加 2 行直传（不经过观察期）。
func TestFollow_OnlyEntryGoesDirectAfterGrace(t *testing.T) {
	start := time.Date(2026, 12, 20, 11, 0, 0, 0, time.UTC)
	fake := clock.NewFake(start)
	const (
		exitGrace = 30 * time.Second
		probation = time.Hour
	)
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Clock = fake
		c.Security.TranscriptWatchInterval = watchInterval
		c.WatchForeignGrace = time.Millisecond
		c.WatchForeignProbation = probation
		c.WatchExitGrace = exitGrace
	})
	folder := startOf(m)
	sid := uuid.NewString()
	const rowID = "row-view-direct"

	// 经生产路径登记跟随条目并同步尾部（文件尚不存在，监视器从 0 起）；
	// 同步 worker 在测试管理器里不自动启动，手动出队消化。
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionFollow, SessionRowID: rowID,
		ClaudeSessionID: sid, Cwd: folder, ImportHistory: true,
	})
	entry, ok := m.follow[rowID]
	require.True(t, ok, "session.follow 登记条目")
	require.Len(t, m.followSyncs, 1, "新条目排进同步队列")
	m.syncFollowEntry(<-m.followSyncs)
	m.mu.Lock()
	watcher := entry.w
	m.mu.Unlock()
	require.NotNil(t, watcher, "同步成功后起监视器")

	// 首轮轮询：没有会话也没有本行进程，rebind 记下退出时刻。
	require.Eventually(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return !entry.exitAt.IsZero()
	}, 5*time.Second, 5*time.Millisecond, "从未起过进程的条目首拍也应记下“进程已退出”的时刻")
	m.mu.Lock()
	exitAt := entry.exitAt
	m.mu.Unlock()
	assert.True(t, exitAt.Equal(start), "退出时刻取注入时钟的当前时刻")
	assert.False(t, watcher.directMode(), "退出宽限内还不是直传模式")

	fake.Advance(exitGrace + time.Second)
	assert.True(t, watcher.directMode(), "过了退出宽限应进入直传模式")

	u1, u2 := uuid.NewString(), uuid.NewString()
	appendLines(t, m, folder, sid,
		userLine(sid, u1, "2026-12-20T11:01:00Z", "直传第一行"),
		userLine(sid, u2, "2026-12-20T11:01:05Z", "直传第二行"))
	// 观察期（1 小时）远未到：能在宽限后上传就证明走的是直传模式。
	require.Eventually(t, func() bool {
		return len(foreignUploads(up.snapshot())) >= 2
	}, 5*time.Second, 5*time.Millisecond, "宽限后的 2 行应直传（跳过观察期）")

	foreign := foreignUploads(up.snapshot())
	require.Len(t, foreign, 2, "追加 2 行直传")
	assert.Equal(t, "直传第一行", foreign[0].Text)
	assert.Equal(t, "直传第二行", foreign[1].Text)
	assert.Equal(t, u1+"#0", foreign[0].UUID, "带 <行uuid>#0 幂等键")
	assert.Equal(t, u2+"#0", foreign[1].UUID, "带 <行uuid>#0 幂等键")
	for _, msg := range foreign {
		assert.Equal(t, agentserver.MessageOriginLocalWindow, msg.Origin)
	}
	assert.Equal(t, 0, m.Count(), "从未起进程：会话表为空")
	for _, f := range up.snapshot() {
		assert.NotEqual(t, agentserver.FrameError, f.Type, "只登记跟随条目不得回错误帧")
	}
}

// TestFollow_OnlyEntry_TakeoverGuardStillApplies 接管守卫仍然生效：只登记了
// 跟随条目的行，transcript 60 秒内有写入时接管（session.resume，fork=false）
// 被拒（session_active_locally）、不占并发名额、会话表仍为空；把修改时间推
// 到 61 秒前再发，进入 spawnAndRun 起进程的路径。
func TestFollow_OnlyEntry_TakeoverGuardStillApplies(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Now = func() time.Time { return now }
	})
	folder := startOf(m)
	sid := uuid.NewString()
	const rowID = "row-view-takeover"

	// 只登记跟随条目（不起进程、不跑同步）。
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionFollow, SessionRowID: rowID,
		ClaudeSessionID: sid, Cwd: folder, ImportHistory: true,
	})
	require.Contains(t, m.follow, rowID, "先登记跟随条目")
	require.Equal(t, 0, m.Count(), "登记跟随条目不起进程")

	path := writeTranscript(t, m, folder, sid, now.Add(-10*time.Second))
	m.HandleCommand(takeoverFrame(rowID, sid, folder, false))

	frames := up.awaitFrames(t, 1)
	require.Len(t, frames, 1, "60 秒内有写入：只回拒绝错误帧，不起进程")
	assert.Equal(t, agentserver.FrameError, frames[0].Type)
	assert.Equal(t, "session_active_locally", frames[0].Error)
	assert.Equal(t, agentserver.FrameSessionResume, frames[0].Received)
	assert.Equal(t, rowID, frames[0].SessionRowID)
	assert.Contains(t, frames[0].Message, "确认停止后重试")
	assert.Equal(t, 0, m.Count(), "被拒接管不占并发名额")
	m.mu.Lock()
	_, occupied := m.sessions[rowID]
	m.mu.Unlock()
	assert.False(t, occupied, "会话表仍为空")

	// 修改时间推到 61 秒前：守卫放行，进入起进程的路径。
	old := now.Add(-61 * time.Second)
	require.NoError(t, os.Chtimes(path, old, old))
	m.HandleCommand(takeoverFrame(rowID, sid, folder, false))

	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState &&
				f.State == agentserver.SessionStateSpawning &&
				f.SessionRowID == rowID {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "mtime 出窗后应进入 spawnAndRun 起进程")
	assert.Equal(t, 1, m.Count(), "守卫放行后占一个并发名额")
	activeRejects := 0
	for _, f := range up.snapshot() {
		if f.Type == agentserver.FrameError && f.Error == "session_active_locally" {
			activeRejects++
		}
	}
	assert.Equal(t, 1, activeRejects, "mtime 出窗后不再被守卫拦")
}

// TestFollow_UnspawnedEntryUploadsImmediately 服务器注明“从未起过进程”的
// 条目（票 65 的只读跟随行）不套用退出宽限与观察期：登记后电脑上新写的
// 内容在下一拍直接上传（带本机窗口标注与幂等键），不挂起观察。对照：没有
// 这个标记的条目，同样的写入停在观察期里。
func TestFollow_UnspawnedEntryUploadsImmediately(t *testing.T) {
	start := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	fake := clock.NewFake(start)
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Clock = fake
		// 监视间隔为 0：登记时不启动监视协程，由用例自己逐拍轮询（两者并存
		// 会同时读写同一个监视器）。
		c.Security.TranscriptWatchInterval = 0
		c.WatchForeignGrace = time.Millisecond
		c.WatchForeignProbation = time.Hour
		c.WatchExitGrace = 30 * time.Second
	})
	folder := startOf(m)
	register := func(rowID string, unspawned bool) *followEntry {
		sid := uuid.NewString()
		m.HandleCommand(agentserver.Frame{
			Type: agentserver.FrameSessionFollow, SessionRowID: rowID,
			ClaudeSessionID: sid, Cwd: folder, ImportHistory: true, Unspawned: unspawned,
		})
		entry := m.follow[rowID]
		m.syncFollowEntry(<-m.followSyncs)
		w := m.newWatcher(entry)
		m.mu.Lock()
		entry.w = w
		m.mu.Unlock()
		w.lastPath = w.targetPath()
		return entry
	}
	direct := register("row-unspawned", true)
	deferred := register("row-plain", false)

	for _, entry := range []*followEntry{direct, deferred} {
		appendLines(t, m, folder, entry.claudeSID,
			userLine(entry.claudeSID, "u-"+entry.rowID, start.Format(time.RFC3339), "电脑上刚写的："+entry.rowID))
		entry.w.pollOnce()
	}

	foreign := foreignUploads(up.snapshot())
	require.Len(t, foreign, 1, "只有注明从未起过进程的条目当场上传")
	assert.Equal(t, "电脑上刚写的：row-unspawned", foreign[0].Text)
	assert.Equal(t, "u-row-unspawned#0", foreign[0].UUID)
	m.mu.Lock()
	directPending, deferredPending := direct.pending, deferred.pending
	m.mu.Unlock()
	assert.Equal(t, 0, directPending, "直接上传的条目没有挂起行")
	assert.Equal(t, 1, deferredPending, "没有标记的条目停在观察期")
}
