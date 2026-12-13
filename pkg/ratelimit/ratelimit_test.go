package ratelimit_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/ratelimit"
)

// TestLimiter_AllowsBurstThenDenies 是令牌桶的基本行为：
// 容量以内的连续取用全部放行，超出后拒绝并给出再等时长。
func TestLimiter_AllowsBurstThenDenies(t *testing.T) {
	fake := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	l := ratelimit.NewLimiter(fake, 5, time.Hour)

	for i := 0; i < 5; i++ {
		ok, after := l.Allow("register:ip:1.2.3.4")
		require.True(t, ok, "第 %d 次应放行", i+1)
		assert.Zero(t, after)
	}
	ok, after := l.Allow("register:ip:1.2.3.4")
	assert.False(t, ok, "第 6 次应拒绝")
	assert.Equal(t, 12*time.Minute, after, "每小时 5 个令牌时，下一个在 12 分钟后")
}

// TestLimiter_BurstCapsCapacity 独立桶容量（票 23）：补充速率 60/分、桶
// 容量 20 时，第 21 次立即拒绝——突发上限不随速率水涨船高。
func TestLimiter_BurstCapsCapacity(t *testing.T) {
	fake := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	l := ratelimit.NewLimiterBurst(fake, 60, time.Minute, 20)
	for i := 0; i < 20; i++ {
		ok, _ := l.Allow("agent:user:u1")
		require.True(t, ok, "第 %d 次应放行（桶容量 20）", i+1)
	}
	ok, _ := l.Allow("agent:user:u1")
	assert.False(t, ok, "第 21 次应拒绝：容量 20 < 速率 60")
}

func TestLimiter_KeysAreIndependent(t *testing.T) {
	l := ratelimit.NewLimiter(clock.NewFake(time.Unix(0, 0).UTC()), 1, time.Minute)
	ok, _ := l.Allow("a")
	require.True(t, ok)
	ok, _ = l.Allow("b")
	require.True(t, ok, "不同的键互不影响")
	ok, after := l.Allow("a")
	assert.False(t, ok)
	assert.Equal(t, time.Minute, after)
}

func TestLimiter_RefillsContinuously_WithFakeClock(t *testing.T) {
	fake := clock.NewFake(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	// 每小时 2 个令牌：半小时补出 1 个。
	l := ratelimit.NewLimiter(fake, 2, time.Hour)

	ok, _ := l.Allow("k")
	require.True(t, ok)
	ok, _ = l.Allow("k")
	require.True(t, ok, "容量 2，第二次仍放行")
	ok, _ = l.Allow("k")
	require.False(t, ok, "桶已取空")

	fake.Advance(30 * time.Minute) // 补出 1 个完整令牌
	ok, _ = l.Allow("k")
	require.True(t, ok, "半小时后应有一个完整令牌")

	dry, after := l.Allow("k") // 又取空：再等半小时
	assert.False(t, dry)
	assert.Equal(t, 30*time.Minute, after)
}

// TestLimiter_DoesNotOverfill 保持上限：长时间不用也不会攒出超容量的令牌。
func TestLimiter_DoesNotOverfill(t *testing.T) {
	fake := clock.NewFake(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	l := ratelimit.NewLimiter(fake, 3, time.Hour)

	fake.Advance(100 * time.Hour) // 足够补很多令牌
	for i := 0; i < 3; i++ {
		ok, _ := l.Allow("k")
		require.True(t, ok, "第 %d 次应放行", i+1)
	}
	ok, _ := l.Allow("k")
	assert.False(t, ok, "令牌数封顶在容量，不随闲置时间增长")
}

// TestLimiter_SweepsIdleBuckets 回收久未取用且已回满的桶。
func TestLimiter_SweepsIdleBuckets(t *testing.T) {
	fake := clock.NewFake(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	l := ratelimit.NewLimiter(fake, 1, time.Minute)

	ok, _ := l.Allow("idle-key")
	require.True(t, ok)
	fake.Advance(3 * time.Hour)    // 超过回收周期与 2*per 的闲置线，桶已回满
	ok, _ = l.Allow("trigger-key") // 触发一次回收
	require.True(t, ok)
	assert.Equal(t, 1, l.Len(), "闲置桶应被回收，只留下刚创建的桶")
	ok, _ = l.Allow("idle-key")
	assert.True(t, ok, "回收后新桶重新满额放行")
}
