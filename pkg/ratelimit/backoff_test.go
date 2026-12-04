package ratelimit_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/ratelimit"
)

// newBackoff 返回用于测试的退避器：窗口 15 分钟、阈值 5、起步 1 分钟、上限 15 分钟。
func newBackoff(start time.Time) (*clock.Fake, *ratelimit.Backoff) {
	fake := clock.NewFake(start)
	return fake, ratelimit.NewBackoff(fake, 5, 15*time.Minute, time.Minute, 15*time.Minute)
}

func TestBackoff_AllowsBelowThreshold(t *testing.T) {
	_, b := newBackoff(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	for i := 0; i < 4; i++ {
		b.RecordFailure("u")
		ok, after := b.Allow("u")
		require.True(t, ok, "失败 %d 次仍应放行", i+1)
		assert.Zero(t, after)
	}
}

func TestBackoff_StartsDelayingAfterThreshold(t *testing.T) {
	fake, b := newBackoff(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	for i := 0; i < 5; i++ {
		b.RecordFailure("u")
	}
	ok, after := b.Allow("u")
	assert.False(t, ok, "满 5 次失败后开始延迟")
	assert.Equal(t, time.Minute, after, "起步延迟 1 分钟")

	// 被拒的尝试也记一次失败：等待期满后，下一次延迟翻倍。
	b.RecordFailure("u")
	fake.Advance(time.Minute + time.Second)
	ok, after = b.Allow("u")
	assert.False(t, ok)
	assert.Equal(t, 2*time.Minute, after, "延迟翻倍")
}

// TestBackoff_DoublesUpToCap 用更紧的参数验证翻倍阶梯与上限：
// 阈值 2、窗口 1 小时、起步 1 分钟、上限 5 分钟。
// 默认参数下（窗口 15 分钟）阶梯爬到上限之前最早的失败就已滑出窗口，
// 所以翻倍封顶要用长窗口才观察得到。
func TestBackoff_DoublesUpToCap(t *testing.T) {
	fake := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	b := ratelimit.NewBackoff(fake, 2, time.Hour, time.Minute, 5*time.Minute)

	want := []time.Duration{
		time.Minute, 2 * time.Minute, 4 * time.Minute,
		5 * time.Minute, // 8 分钟封顶在 5 分钟
	}
	for i, expect := range want {
		if i == 0 {
			b.RecordFailure("u")
			b.RecordFailure("u")
		} else {
			b.RecordFailure("u")
			fake.Advance(want[i-1] + time.Second) // 等过上一轮延迟再来
		}
		ok, after := b.Allow("u")
		require.False(t, ok, "第 %d 轮应继续延迟", i+1)
		assert.Equal(t, expect, after, "第 %d 轮延迟", i+1)
	}
}

func TestBackoff_WindowSlidesBackToClean(t *testing.T) {
	fake, b := newBackoff(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	for i := 0; i < 5; i++ {
		b.RecordFailure("u")
	}
	_, after := b.Allow("u")
	require.Equal(t, time.Minute, after)

	// 窗口滑走（15 分钟）后，失败计数清零，回到初始放行状态。
	fake.Advance(15*time.Minute + time.Second)
	ok, after := b.Allow("u")
	assert.True(t, ok, "窗口滑走后不做永久锁定")
	assert.Zero(t, after)
}

func TestBackoff_ResetClearsState(t *testing.T) {
	_, b := newBackoff(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	for i := 0; i < 5; i++ {
		b.RecordFailure("u")
	}
	ok, _ := b.Allow("u")
	require.False(t, ok)
	b.Reset("u")
	ok, after := b.Allow("u")
	assert.True(t, ok, "成功登录后重置，立即放行")
	assert.Zero(t, after)
}

func TestBackoff_KeysAreIndependent(t *testing.T) {
	_, b := newBackoff(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	for i := 0; i < 5; i++ {
		b.RecordFailure("user:a@example.com")
	}
	ok, _ := b.Allow("user:a@example.com")
	require.False(t, ok)
	ok, _ = b.Allow("user:b@example.com")
	assert.True(t, ok, "另一个键不受影响")
	ok, _ = b.Allow("ip:1.2.3.4")
	assert.True(t, ok, "地址键不受影响")
}

func TestBackoff_HonorsBlockedUntilWithoutNewFailure(t *testing.T) {
	fake, b := newBackoff(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	for i := 0; i < 5; i++ {
		b.RecordFailure("u")
	}
	_, _ = b.Allow("u") // 设定 blockedUntil = now + 1min

	fake.Advance(10 * time.Second) // 还在封锁期内
	ok, after := b.Allow("u")
	assert.False(t, ok)
	assert.Equal(t, 50*time.Second, after, "封锁期内返回剩余等待，不再叠加翻倍")
}
