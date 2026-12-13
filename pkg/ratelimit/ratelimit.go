// Package ratelimit 提供进程内限流（按客户端地址、用户、邮箱分别计数）
// 与登录退避。桶与状态都在内存里，单副本够用；阈值见 system-design 第 4、6 节。
package ratelimit

import (
	"sync"
	"time"

	"git.podcode.net/podcode/hermes/pkg/clock"
)

// Limiter 是按键共享一个令牌桶的限流器：每 per 时间补充 events 个令牌，
// 桶容量等于 events。进程内实现，重启即清零——限流是尽力而为的节流，
// 不是审计口径。时间一律来自注入的时钟，测试用假时钟推进。
//
// 键由调用方拼装。IP 一类的键取不到时上层用空串拼键（pkg/contextx 的约定），
// 所有未知来源因此共用同一个桶：限流退化为全局节流，不会报错。
type Limiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	events  int
	per     time.Duration
	// burst 是桶容量（票 23）：默认等于 events（NewLimiter 语义不变）。
	burst     int
	clock     clock.Clock
	lastSweep time.Time
}

// bucket 是一个键的令牌桶。
type bucket struct {
	tokens float64
	last   time.Time // 最近一次取用或补充的时间
}

// NewLimiter 返回每 per 时间补充 events 个令牌、容量等于 events 的限流器。
// 例：NewLimiter(clock, 5, time.Hour) 即每小时 5 次。
func NewLimiter(clock clock.Clock, events int, per time.Duration) *Limiter {
	if events < 1 {
		events = 1
	}
	if per <= 0 {
		per = time.Second
	}
	return &Limiter{
		buckets:   make(map[string]*bucket),
		events:    events,
		burst:     events, // 默认桶容量=单周期速率（旧行为；NewLimiterBurst 才分开）
		per:       per,
		clock:     clock,
		lastSweep: clock.Now(),
	}
}

// NewLimiterBurst 返回补充速率 events/per、桶容量 burst 的限流器（票 23）：
// burst < 1 回退 events；burst > events 也合法（桶可以比单周期速率大）。
func NewLimiterBurst(clock clock.Clock, events int, per time.Duration, burst int) *Limiter {
	if burst < 1 {
		burst = events
	}
	l := NewLimiter(clock, events, per)
	l.burst = burst
	return l
}

// Allow 报告 key 现在是否放行；不放行时返回距下一个令牌的时长
// （向上取整到整秒，供 meta.retry_after 使用）。
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sweepIfDue()
	now := l.clock.Now()
	b := l.buckets[key]
	if b == nil {
		b = &bucket{tokens: float64(l.burst), last: now}
		l.buckets[key] = b
	}
	l.refill(b, now)
	if b.tokens >= 1 {
		b.tokens--
		b.last = now
		return true, 0
	}
	need := (1 - b.tokens) / (float64(l.events) / l.per.Seconds())
	return false, secondsCeil(time.Duration(need * float64(time.Second)))
}

// refill 按经过的时间补充令牌，上限是桶容量（burst，票 23）。调用方必须已持有 l.mu。
func (l *Limiter) refill(b *bucket, now time.Time) {
	elapsed := now.Sub(b.last).Seconds()
	if elapsed <= 0 {
		return
	}
	b.tokens = min64(float64(l.burst), b.tokens+elapsed*(float64(l.events)/l.per.Seconds()))
	b.last = now
}

// sweepThreshold 是触发回收的桶数上限：超过即扫，即使未到周期。
const sweepThreshold = 4096

// sweepIfDue 每小时（或桶数超限时）回收久未取用的桶：闲置超过 2*per 的桶
// 按速率早已补满，删掉后下次取用等价于新桶，不会改变放行结果。
// 防止按 IP/邮箱开键把内存拖大。调用方必须已持有 l.mu。
func (l *Limiter) sweepIfDue() {
	now := l.clock.Now()
	due := now.Sub(l.lastSweep) >= time.Hour || len(l.buckets) >= sweepThreshold
	if !due {
		return
	}
	l.lastSweep = now
	for key, b := range l.buckets {
		if now.Sub(b.last) > 2*l.per {
			delete(l.buckets, key)
		}
	}
}

func min64(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

// secondsCeil 把正时长向上取整到整秒；非正数保持原值（0 表示立刻可重试）。
func secondsCeil(d time.Duration) time.Duration {
	if d <= 0 {
		return d
	}
	return ((d + time.Second - 1) / time.Second) * time.Second
}

// Len 返回当前桶数：供运维观察与测试断言回收行为。
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}
