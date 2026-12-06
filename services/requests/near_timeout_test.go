package requests_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// TestNearTimeoutEnqueuedWhenWaitLongEnough 等待窗口 ≥2 分钟时，请求创建
// 会额外入队一条临近超时提醒：not_before = 创建时刻 + 等待窗口 − 60 秒；
// 常规通知仍是 grace 之后（P2-03）。
func TestNearTimeoutEnqueuedWhenWaitLongEnough(t *testing.T) {
	h := start(t)
	done, cancel := h.awaitInBackground("near-sess-1")
	defer cancel()
	_ = done

	row := h.waitForPending(t, "near-sess-1")
	require.Eventually(t, func() bool {
		h.Notif.mu.Lock()
		defer h.Notif.mu.Unlock()
		return len(h.Notif.requests) == 1 && len(h.Notif.nearCalls) == 1
	}, 2*time.Second, 5*time.Millisecond, "两种通知都必须入队")

	created := h.Clock.Now()
	h.Notif.mu.Lock()
	defer h.Notif.mu.Unlock()
	assert.Equal(t, created.Add(15*time.Second), h.Notif.requests[0].NotBefore)
	assert.Equal(t, created.Add(300*time.Second-60*time.Second), h.Notif.nearCalls[0].NotBefore)
	assert.Equal(t, row.ID, h.Notif.nearCalls[0].RequestID)
}

// TestNearTimeoutSkippedWhenWaitShort 等待窗口不足 2 分钟时不入队临近
// 超时提醒（窗口太短，提醒没有意义）。
func TestNearTimeoutSkippedWhenWaitShort(t *testing.T) {
	h := start(t)
	require.NoError(t, h.DB.Model(&model.UserSettings{}).
		Where("user_id = ?", h.UserID).Update("wait_seconds", 60).Error)

	done, cancel := h.awaitInBackground("near-sess-2")
	defer cancel()
	_ = done

	h.waitForPending(t, "near-sess-2")
	require.Eventually(t, func() bool {
		h.Notif.mu.Lock()
		defer h.Notif.mu.Unlock()
		return len(h.Notif.requests) == 1
	}, 2*time.Second, 5*time.Millisecond, "常规通知仍要入队")

	h.Notif.mu.Lock()
	defer h.Notif.mu.Unlock()
	assert.Empty(t, h.Notif.nearCalls)
}
