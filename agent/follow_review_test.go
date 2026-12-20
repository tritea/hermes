// 票 64 独立审查后的回归用例：结束后立刻再发不被守卫误拒、同步队列满或读
// 失败的条目会补排、读窗不丢首行与半行、直传跳过打断标记行、挂起行数每拍
// 发布。
package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// TestFollowResend_RightAfterExitNotBlocked 点“结束”后马上从输入框发话：
// 行上已没有存活进程，自动续开前过守卫 (A)。最后写记录的是网页这边刚退
// 出的进程，不算电脑上的窗口在写，不得回 session_active_locally。监视间隔
// 拉到一小时：退出时刻只能由收尾路径记下，监视器这一拍帮不上忙。
func TestFollowResend_RightAfterExitNotBlocked(t *testing.T) {
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Security.TranscriptWatchInterval = time.Hour
	})
	folder := startOf(m)
	const sid = "33333333-4444-4555-8666-777777777777"
	startSession(t, m, folder, "row-again", sid, "第一条")
	waitForState(t, up, agentserver.SessionStateIdle, 5*time.Second)

	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameSessionStop, SessionRowID: "row-again"})
	waitForState(t, up, agentserver.SessionStateExited, 10*time.Second)
	// 网页这边刚退出的进程写下的最后一行还在记录里（修改时间就是刚才）。
	appendLines(t, m, folder, sid,
		userLine(sid, "44444444-5555-4666-8777-888888888888", time.Now().UTC().Format(time.RFC3339), "网页这边的最后一行"))

	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameMessageSend, SessionRowID: "row-again",
		ClaudeSessionID: sid, Cwd: folder, Text: "结束后马上再发",
	})
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateSpawning {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "结束后再发应自动续开")
	for _, f := range up.snapshot() {
		if f.Type == agentserver.FrameError {
			assert.NotEqual(t, agentserver.AgentRejectSessionActiveLocally, f.Error,
				"最后写者是网页这边刚退出的进程，不得判成电脑上的窗口在写")
		}
	}
}

// TestFollow_RequeueWhenSyncNotDone 没同步成功的条目（队列满被丢、读取失
// 败）在下次收到 session.follow 时补排；同步过的与排在队列里的不重复排。
func TestFollow_RequeueWhenSyncNotDone(t *testing.T) {
	m, _ := newTestManager(t, nil)
	folder := startOf(m)
	follow := func(rowID string) agentserver.Frame {
		return agentserver.Frame{
			Type: agentserver.FrameSessionFollow, SessionRowID: rowID,
			ClaudeSessionID: followUUID, Cwd: folder,
		}
	}

	// queueLen 是队列里的待同步条目数。
	queueLen := func() int { return len(m.followSyncs) }

	t.Run("queued entry is not enqueued twice", func(t *testing.T) {
		m.HandleCommand(follow("row-q"))
		m.HandleCommand(follow("row-q"))
		assert.Equal(t, 1, queueLen(), "已在队列里的条目不重复排")
	})

	t.Run("failed sync is retried on the next frame", func(t *testing.T) {
		m.finishFollowSync(m.follow["row-q"], false)
		m.HandleCommand(follow("row-q"))
		assert.Equal(t, 2, queueLen(), "同步失败的条目下次收到帧时补排")
	})

	t.Run("synced entry is not synced again", func(t *testing.T) {
		entry := <-m.followSyncs
		m.finishFollowSync(entry, true)
		m.HandleCommand(follow(entry.rowID))
		assert.Equal(t, 1, queueLen(), "同步过的条目不再排")
	})

	t.Run("entry dropped by a full queue is retried", func(t *testing.T) {
		// 腾空队列，再灌满。
		for queueLen() > 0 {
			m.finishFollowSync(<-m.followSyncs, true)
		}
		dropped := ""
		for i := 0; i < followSyncQueueSize+1; i++ {
			rowID := fmt.Sprintf("row-full-%d", i)
			m.HandleCommand(follow(rowID))
			dropped = rowID
		}
		require.Equal(t, followSyncQueueSize, queueLen(), "队列满即丢")
		entry := m.follow[dropped]
		m.mu.Lock()
		inQueue := entry.syncing
		m.mu.Unlock()
		assert.False(t, inQueue, "被丢的条目不留在“排队中”状态")
		m.finishFollowSync(<-m.followSyncs, true)
		m.HandleCommand(follow(dropped))
		assert.Equal(t, followSyncQueueSize, queueLen(), "腾出位置后再收到帧，被丢的条目补排")
	})
}

// TestSyncFollowEntry_SyncMarksEntryDone 同步成功才把条目记成“已同步”并起
// 监视器；同步失败的条目既不记完成也不起监视器（从 0 起会把整份记录当成
// 新增）。读取失败在 Windows 上造不出来，失败分支经 finishFollowSync 直接验。
func TestSyncFollowEntry_SyncMarksEntryDone(t *testing.T) {
	m, _ := newTestManager(t, func(c *SessionConfig) {
		c.Security.TranscriptWatchInterval = watchInterval
	})
	folder := startOf(m)
	entry, _ := m.registerFollow("row-done", watchSID, folder)
	m.finishFollowSync(entry, false)
	m.mu.Lock()
	synced, syncing := entry.synced, entry.syncing
	m.mu.Unlock()
	assert.False(t, synced, "同步失败不记完成")
	assert.False(t, syncing, "同步结束不留在排队中状态")

	m.syncFollowEntry(entry)
	m.mu.Lock()
	synced = entry.synced
	watcher := entry.w
	m.mu.Unlock()
	assert.True(t, synced, "同步成功记完成")
	assert.NotNil(t, watcher, "同步成功后起监视器")
}

// TestReadTranscriptTail_WindowBoundaries 读窗的三处边界：窗口起点恰好落在
// 换行之后时首行是完整的，不能丢；文件末尾是没写完的半行时不同步它，监视器
// 从这一行的开头续读；最后一行完整但没有换行时照常同步。
func TestReadTranscriptTail_WindowBoundaries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tail.jsonl")

	t.Run("first line kept when the window starts after a newline", func(t *testing.T) {
		// 每行连换行恰好 1024 字节，共 320 行 = 320 KiB；窗口 256 KiB 恰好从
		// 第 65 行开头起（前一字节是换行），装得下 256 行。
		const rowLen = 1024
		rowShape := `{"type":"user","uuid":"u","message":{"content":"x"},"pad":"%s"}` + "\n"
		pad := bytes.Repeat([]byte("a"), rowLen-len(fmt.Sprintf(rowShape, "")))
		row := fmt.Sprintf(rowShape, pad)
		require.Len(t, row, rowLen)
		var body []byte
		for i := 0; i < 320; i++ {
			body = append(body, row...)
		}
		require.NoError(t, os.WriteFile(path, body, 0o644))
		data, offset, err := readTranscriptTail(path)
		require.NoError(t, err)
		assert.Equal(t, int64(len(body)), offset)
		// 每行只含一个换行（行尾）：窗口里的换行数即完整行数。
		count := 0
		for _, b := range data {
			if b == '\n' {
				count++
			}
		}
		assert.Equal(t, 256, count, "256 KiB 窗口恰好装 256 行完整记录，首行不得丢")
	})

	t.Run("half-written last line is left for the watcher", func(t *testing.T) {
		complete := userLine("sid", "a", "2026-12-20T00:00:00Z", "写完的一行") + "\n"
		// 只写到一半的下一行：没有换行，也不是一条完整的记录。
		half := userLine("sid", "b", "2026-12-20T00:00:01Z", "还在写的一行")
		half = half[:len(half)-12]
		body := complete + half
		require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
		data, offset, err := readTranscriptTail(path)
		require.NoError(t, err)
		assert.Equal(t, complete, string(data), "没写完的半行不同步")
		assert.Equal(t, int64(len(complete)), offset, "监视器从半行开头续读")
	})

	t.Run("complete last line without newline is synced", func(t *testing.T) {
		body := userLine("sid", "c", "2026-12-20T00:00:00Z", "没有换行的最后一行")
		require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
		data, offset, err := readTranscriptTail(path)
		require.NoError(t, err)
		assert.Equal(t, body+"\n", string(data))
		assert.Equal(t, int64(len(body)), offset)
	})
}

// TestWatch_DirectModeSkipsInterruptLine 直传模式与同步尾部同一口径：正文
// 恰为打断标记的 user 行不上传（实时路径从不上传它），同一批里的普通行照常。
func TestWatch_DirectModeSkipsInterruptLine(t *testing.T) {
	m, up := newWatchManager(t, func(c *SessionConfig) {
		c.WatchForeignProbation = time.Second
		c.WatchForeignGrace = 0
	})
	folder := startOf(m)
	entry, _ := m.registerFollow("row-direct-skip", watchSID, folder)
	w := m.newWatcher(entry)
	m.mu.Lock()
	entry.exitAt = time.Unix(1, 0) // 进程早已退出且过了宽限：直传模式
	m.mu.Unlock()

	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "skip-1", "2026-12-20T08:00:00Z", interruptMarkerText),
		userLine(watchSID, "skip-2", "2026-12-20T08:00:01Z", "打断之后的正常一行"))
	w.pollOnce()

	foreign := foreignUploads(up.snapshot())
	require.Len(t, foreign, 1, "打断标记行不上传")
	assert.Equal(t, "打断之后的正常一行", foreign[0].Text)
}

// TestWatch_PendingPublishedOnTheSamePoll 有新增行的这一拍就把挂起行数发布
// 到条目（守卫 B 的取料），不等下一拍。
func TestWatch_PendingPublishedOnTheSamePoll(t *testing.T) {
	m, up := newWatchManager(t, func(c *SessionConfig) {
		c.WatchForeignProbation = time.Hour
		c.WatchForeignGrace = watchGrace
	})
	folder := startOf(m)
	sess, w := newWatchedSession(t, m, "row-pend", watchSID)
	w.lastPath = w.targetPath()
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "pend-1", "2026-12-20T08:00:00Z", "身份未知的一行"))
	w.pollOnce()

	m.mu.Lock()
	pending := m.follow[sess.rowID].pending
	m.mu.Unlock()
	assert.Equal(t, 1, pending, "新增行所在的那一拍就发布挂起行数")
	assert.Empty(t, foreignUploads(up.snapshot()), "观察期内不上传")
}
