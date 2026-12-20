// 票 64 的监视器行为用例：直传模式等 OS 进程真正退出（§4 风险 1）、
// staleContext 只在进程存活期间置位、提示行固定 uuid 与中性文案。
package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// TestWatch_DirectModeWaitsForOSExit 直传模式等 OS 进程退出（§0 第 4 条）：
// 会话已收尾删除、但本行进程的 Wait 尚未关闭（事件通道先关、进程仍活）时，
// 轮询仍按“自己行/外部行”判定——自己的行不上传、外部行走普通判定；进程
// 确认退出且宽限过后才进直传。旧实现只看会话表，会在这条路径上提前开场。
func TestWatch_DirectModeWaitsForOSExit(t *testing.T) {
	m, up := newWatchManager(t, func(c *SessionConfig) { c.WatchExitGrace = 200 * time.Millisecond })
	folder := startOf(m)
	entry, _ := m.registerFollow("row-direct", watchSID, folder)
	sess := &managedSession{rowID: "row-direct", claudeSID: watchSID, cwd: folder, known: entry.known}
	_ = sess // 会话已收尾删除：不登记进 m.sessions
	// 本行进程 OS 层面还活着（Wait 未关闭）：直传不得提前开场。
	proc := &claudeProcess{done: make(chan struct{})}
	m.mu.Lock()
	entry.lastProc = proc
	entry.known[ownUUID] = true // 自己子进程的行 uuid（退出前已随事件流注册）
	m.mu.Unlock()
	w := m.newWatcher(entry)

	appendLines(t, m, folder, watchSID,
		userLine(watchSID, ownUUID, "2026-12-20T08:00:00Z", "自己进程的尾行"),
		userLine(watchSID, "direct-f1", "2026-12-20T08:00:05Z", "进程活着时的外部行"))
	w.pollOnce()
	time.Sleep(2 * watchGrace)
	w.pollOnce()

	foreign := foreignUploads(up.snapshot())
	require.Len(t, foreign, 1, "进程未确认退出：自己的行不上传，外部行走普通判定")
	assert.Equal(t, "进程活着时的外部行", foreign[0].Text)

	// OS 进程退出（Wait 关闭）→ 首个轮询记 exitAt → 宽限过 → 直传。
	close(proc.done)
	w.pollOnce()                       // 首个轮询：记录退出时刻（exitAt）
	time.Sleep(300 * time.Millisecond) // 越过 200ms 宽限
	// 宽限后的追加只可能是本机窗口写的：uuid 未登记的行当场直传（带幂等
	// 键），已登记身份的自己进程的行永不上传。
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "direct-f2", "2026-12-20T08:01:00Z", "宽限后的第一行"),
		userLine(watchSID, "direct-f3", "2026-12-20T08:01:05Z", "宽限后的外部行"))
	w.pollOnce()

	foreign = foreignUploads(up.snapshot())
	require.Len(t, foreign, 3, "进程活着的外部行 + 直传两行，实际：%v", foreign)
	assert.Equal(t, "进程活着时的外部行", foreign[0].Text)
	assert.Equal(t, "宽限后的第一行", foreign[1].Text, "直传按 transcript 顺序")
	assert.Equal(t, "direct-f2#0", foreign[1].UUID, "直传消息带 <行uuid>#N 幂等键")
	assert.Equal(t, "宽限后的外部行", foreign[2].Text)
	for _, msg := range foreign {
		assert.NotEqual(t, "自己进程的尾行", msg.Text, "已登记 uuid 的自己进程的行永不上传")
	}
}

// TestWatch_StaleContextSetOnlyWhileProcessAlive staleContext 只在进程存活
// 期间置位：进程活着的行检出本机窗口写入 → 条目标“上下文已旧”；无进程的
// 条目（直传）不标。
func TestWatch_StaleContextSetOnlyWhileProcessAlive(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", ownUUID)
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-stale",
		ClaudeSessionID: watchSID, Cwd: folder, Text: "hi",
	})
	waitRoundFinished(t, up)

	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "stale-f1", "2026-12-20T09:00:00Z", "存活期间的外部行"))
	require.Eventually(t, func() bool {
		return len(foreignUploads(up.snapshot())) >= 1
	}, 5*time.Second, 10*time.Millisecond)
	m.mu.Lock()
	entry := m.follow["row-stale"]
	stale := entry != nil && entry.staleContext
	m.mu.Unlock()
	require.True(t, stale, "行上有存活进程时检出本机窗口写入应标“上下文已旧”")

	// 对照：无进程的条目（直传路径）不标。
	entry2, _ := m.registerFollow("row-stale-direct", watchSID, folder)
	w2 := m.newWatcher(entry2)
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "stale-f2", "2026-12-20T09:01:00Z", "直传的外部行"))
	w2.pollOnce()
	require.Eventually(t, func() bool {
		for _, msg := range foreignUploads(up.snapshot()) {
			if msg.Text == "直传的外部行" {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)
	m.mu.Lock()
	stale2 := entry2.staleContext
	m.mu.Unlock()
	assert.False(t, stale2, "无进程的条目直传不置 staleContext")
}

// TestWatch_NoteHasFixedUUIDAndNeutralText 提示文案是中性说法（票 64 验收
// 4），固定 uuid `hermes:note:local_window`（服务端按它去重，代理重启不再
// 重复）；每条目一次；不带 origin。
func TestWatch_NoteHasFixedUUIDAndNeutralText(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", ownUUID)
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-note",
		ClaudeSessionID: watchSID, Cwd: folder, Text: "hi",
	})
	waitRoundFinished(t, up)

	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "note-f1", "2026-12-20T10:00:00Z", "触发提示的外部行"))
	require.Eventually(t, func() bool {
		return len(systemNotes(up.snapshot())) >= 1
	}, 5*time.Second, 10*time.Millisecond)

	notes := systemNotes(up.snapshot())
	require.Len(t, notes, 1)
	assert.Equal(t, watchNoteUUID, notes[0].UUID)
	assert.Equal(t, watchNoteText, notes[0].Text, "中性说法：不再有“请勿再用旧窗口”的规范")
	assert.Contains(t, notes[0].Text, "电脑上的窗口")
	assert.Empty(t, notes[0].Origin, "提示是系统行，不带本机窗口标注")

	// 第二个批次只上传行，提示不重复。
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "note-f2", "2026-12-20T10:01:00Z", "第二批外部行"))
	require.Eventually(t, func() bool {
		for _, msg := range foreignUploads(up.snapshot()) {
			if msg.Text == "第二批外部行" {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)
	assert.Len(t, systemNotes(up.snapshot()), 1, "提示只出现一次")
}
