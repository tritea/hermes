// 代理拒绝的可见化（票 27）：错误帧带回执目标（session_row_id + received）、
// 急停状态切换通知上层重发 announce、announce 帧带 paused 字段。
package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// TestSessionError_CarriesRowIDAndReceived 错误帧带 session_row_id 与
// received：服务器据此把拒绝路由到会话/消息的可见结果。
func TestSessionError_CarriesRowIDAndReceived(t *testing.T) {
	m, up := newTestManager(t, nil)
	// 缺 claude 会话键的 session.start：handleStart 回 invalid_frame。
	m.HandleCommand(agentserver.Frame{
		Type:         agentserver.FrameSessionStart,
		SessionRowID: "row-note",
	})
	frames := up.awaitFrames(t, 1)
	last := frames[len(frames)-1]
	assert.Equal(t, agentserver.FrameError, last.Type)
	assert.Equal(t, "invalid_frame", last.Error)
	assert.Equal(t, agentserver.FrameSessionStart, last.Received)
	assert.Equal(t, "row-note", last.SessionRowID, "错误帧必须带回执目标")
}

// TestPauseCheck_NotifiesTransitionBothWays 急停状态切换（两个方向）各通知
// 一次回调，上层据此立即重发 announce。
func TestPauseCheck_NotifiesTransitionBothWays(t *testing.T) {
	pauseFile := filepath.Join(t.TempDir(), "paused")
	changes := make(chan bool, 4)
	m, _ := newTestManager(t, func(c *SessionConfig) {
		c.Security.PauseFile = pauseFile
		c.OnPauseChange = func(paused bool) { changes <- paused }
	})

	require.False(t, m.PauseCheck())
	require.NoError(t, CreatePauseFile(pauseFile))
	require.True(t, m.PauseCheck())
	select {
	case got := <-changes:
		assert.True(t, got, "激活应通知 true")
	case <-time.After(time.Second):
		t.Fatal("急停激活没有通知回调")
	}

	require.NoError(t, RemovePauseFile(pauseFile))
	require.False(t, m.PauseCheck())
	select {
	case got := <-changes:
		assert.False(t, got, "解除应通知 false")
	case <-time.After(time.Second):
		t.Fatal("急停解除没有通知回调")
	}

	// 状态不变不重复通知。
	require.False(t, m.PauseCheck())
	select {
	case got := <-changes:
		t.Fatalf("状态未切换不该通知，收到 %v", got)
	case <-time.After(100 * time.Millisecond):
	}
}

// TestAnnounce_CarriesPaused announce 帧带 paused 字段（网页显示“已暂停”）。
func TestAnnounce_CarriesPaused(t *testing.T) {
	client := NewClient(ClientConfig{})
	announce := agentAnnouncer{
		client:  client,
		folders: []string{`C:/work/demo`},
		paused:  func() bool { return true },
	}
	announce.send()
	frames, _ := client.queue.take()
	require.Len(t, frames, 1)
	assert.Equal(t, agentserver.FrameWhitelistAnnounce, frames[0].Type)
	assert.True(t, frames[0].Paused, "announce 必须带急停状态")
}
