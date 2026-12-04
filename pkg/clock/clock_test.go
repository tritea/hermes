package clock_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/clock"
)

func TestSystem_Now_ReturnsUTC(t *testing.T) {
	before := time.Now().UTC()
	got := clock.NewSystem().Now()
	after := time.Now().UTC()
	require.False(t, got.Before(before))
	require.False(t, got.After(after))
	assert.Equal(t, time.UTC, got.Location())
}

func TestFake_Advance_FiresTimersInDeadlineOrder(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	f := clock.NewFake(start)

	first := f.After(5 * time.Second)
	second := f.After(10 * time.Second)

	// 未推进时，谁都不触发，Now 原地不动。
	select {
	case <-first:
		t.Fatal("计时器在 Advance 之前就触发了")
	default:
	}
	assert.Equal(t, start, f.Now())

	// 推进 6 秒：只有 5 秒的计时器到期。
	f.Advance(6 * time.Second)
	select {
	case at := <-first:
		assert.Equal(t, start.Add(6*time.Second), at)
	default:
		t.Fatal("推进 6 秒后 5 秒计时器没有触发")
	}
	select {
	case <-second:
		t.Fatal("10 秒计时器不该触发")
	default:
	}

	// 再推进 4 秒：第二个计时器到期。
	f.Advance(4 * time.Second)
	select {
	case at := <-second:
		assert.Equal(t, start.Add(10*time.Second), at)
	default:
		t.Fatal("推进到 10 秒后第二个计时器没有触发")
	}
}

func TestFake_After_NonBlockingWhenReaderIsSlow(t *testing.T) {
	f := clock.NewFake(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	ch := f.After(1 * time.Second)
	// 通道容量为 1：触发时读者不在场，值也不丢。
	f.Advance(2 * time.Second)
	f.Advance(1 * time.Second) // 读者仍未读， Advance 不应阻塞
	select {
	case <-ch:
	default:
		t.Fatal("触发的值丢失了")
	}
}

func TestFake_ConcurrentNowAndAdvance_NoRace(t *testing.T) {
	f := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	ch := f.After(time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 20 {
			_ = f.Now()
		}
	}()
	f.Advance(2 * time.Second)
	<-ch
	<-done
}
