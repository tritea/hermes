package clock

import (
	"sync"
	"time"
)

// Fake 是测试用的假时钟：Now() 可被 Advance 推进，
// After(d) 注册的计时器在 Advance 推进到期限时立即触发。
// 它像生产时钟一样只有一个时间源，并发安全。
type Fake struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

type fakeTimer struct {
	deadline time.Time
	ch       chan time.Time
	fired    bool
}

// NewFake 返回从 start 起步的假时钟。
func NewFake(start time.Time) *Fake {
	return &Fake{now: start.UTC()}
}

// Now 返回假时钟的当前时间。
func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// After 注册一个计时器，返回它的触发通道。通道容量为 1，读慢一点也不会丢。
func (f *Fake) After(d time.Duration) <-chan time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := &fakeTimer{deadline: f.now.Add(d), ch: make(chan time.Time, 1)}
	f.timers = append(f.timers, t)
	return t.ch
}

// Advance 把时钟推进 d，并按到期顺序触发所有到期的计时器。
func (f *Fake) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
	for {
		next := f.nextDue()
		if next == nil {
			return
		}
		next.fired = true
		next.ch <- f.now
	}
}

// nextDue 返回最早到期且尚未触发的计时器；没有到期的返回 nil。
// 调用方必须已持有 f.mu。
func (f *Fake) nextDue() *fakeTimer {
	var due *fakeTimer
	for _, t := range f.timers {
		if t.fired || t.deadline.After(f.now) {
			continue
		}
		if due == nil || t.deadline.Before(due.deadline) {
			due = t
		}
	}
	return due
}
