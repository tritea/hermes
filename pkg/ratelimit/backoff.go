package ratelimit

import (
	"sync"
	"time"

	"git.podcode.net/podcode/hermes/pkg/clock"
)

// Backoff 是登录退避：同一键在 window 内失败满 threshold 次后开始延迟，
// 每多一次失败延迟翻倍，上限 max。窗口滑走后回到初始状态，不做永久锁定
// （system-design 第 6 节“登录失败”）。按用户与地址各记一份键。
type Backoff struct {
	mu        sync.Mutex
	state     map[string]*backoffState
	clock     clock.Clock
	threshold int
	window    time.Duration
	base      time.Duration
	max       time.Duration
	lastSweep time.Time
}

type backoffState struct {
	fails        []time.Time // 窗口内的失败时间点
	blockedUntil time.Time   // 当前被延迟到的时刻；零值表示未延迟
}

// NewBackoff 返回一个退避器。threshold 最小为 1，window/base/max 非正时取默认值。
func NewBackoff(clock clock.Clock, threshold int, window, base, max time.Duration) *Backoff {
	if threshold < 1 {
		threshold = 1
	}
	if window <= 0 {
		window = 15 * time.Minute
	}
	if base <= 0 {
		base = time.Minute
	}
	if max <= 0 {
		max = 15 * time.Minute
	}
	return &Backoff{
		state:     make(map[string]*backoffState),
		clock:     clock,
		threshold: threshold,
		window:    window,
		base:      base,
		max:       max,
		lastSweep: clock.Now(),
	}
}

// Allow 报告 key 现在是否放行；不放行时返回还需等待的时长（整秒）。
// 放行不产生任何状态变化；拒绝时把 blockedUntil 推到“现在 + 本次的延迟”。
func (b *Backoff) Allow(key string) (bool, time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sweepIfDue()
	now := b.clock.Now()
	s := b.state[key]
	if s == nil {
		return true, 0
	}
	if wait := time.Duration(0); now.Before(s.blockedUntil) {
		wait = secondsCeil(s.blockedUntil.Sub(now))
		return false, wait
	}
	fails := pruneFails(s.fails, now, b.window)
	s.fails = fails
	if len(fails) < b.threshold {
		return true, 0
	}
	// 第 threshold+1 次尝试起延迟：2^(失败次数-threshold) 个 base，上限 max。
	delay := b.max
	if shifts := len(fails) - b.threshold; shifts < 32 {
		delay = minDur(b.max, time.Duration(1<<uint(shifts))*b.base)
	}
	s.blockedUntil = now.Add(delay)
	return false, secondsCeil(delay)
}

// RecordFailure 记一次失败：进入滑动窗口，供下一次 Allow 计算。
func (b *Backoff) RecordFailure(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.clock.Now()
	s := b.state[key]
	if s == nil {
		s = &backoffState{}
		b.state[key] = s
	}
	s.fails = append(pruneFails(s.fails, now, b.window), now)
}

// Reset 清空一个键的全部退避状态：登录成功后调用。
func (b *Backoff) Reset(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.state, key)
}

// sweepIfDue 每小时回收“窗口已滑走且不再被延迟”的键。调用方必须已持有 b.mu。
func (b *Backoff) sweepIfDue() {
	now := b.clock.Now()
	if now.Sub(b.lastSweep) < time.Hour && len(b.state) < sweepThreshold {
		return
	}
	b.lastSweep = now
	for key, s := range b.state {
		if len(pruneFails(s.fails, now, b.window)) == 0 && !now.Before(s.blockedUntil) {
			delete(b.state, key)
		}
	}
}

// pruneFails 只保留窗口内的失败时间点，返回新的切片，不改原切片。
func pruneFails(fails []time.Time, now time.Time, window time.Duration) []time.Time {
	kept := make([]time.Time, 0, len(fails))
	for _, f := range fails {
		if now.Sub(f) < window {
			kept = append(kept, f)
		}
	}
	return kept
}

func minDur(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
