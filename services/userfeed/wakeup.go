package userfeed

import (
	"sync"
)

// wakeupHub 是本包内置的唤醒信号枢纽：Append 提交后按用户发布信号，
// 长轮询订阅信号后醒来重查数据库（tech-patterns 4.11 的双检）。
// Publish 非阻塞：没人订阅也没关系，醒来的等待者本来就要再查库；
// 通道里最多积一个信号，等待者醒来必查库，不会漏也不会重复投递。
// 生产装配接入 pkg/realtime 的事件总线后，等待一方换到总线上订阅，
// 本枢纽退化为无人订阅的空转（发布是无锁的 map 遍历，成本可忽略）。
type wakeupHub struct {
	mu   sync.Mutex
	subs map[string]map[chan struct{}]struct{}
}

// newWakeupHub 返回空的唤醒枢纽。
func newWakeupHub() *wakeupHub {
	return &wakeupHub{subs: make(map[string]map[chan struct{}]struct{})}
}

// Publish 给该用户全部订阅者发一个信号；通道满就跳过（它醒来会再查库）。
func (h *wakeupHub) Publish(userID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs[userID] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Subscribe 订阅该用户的唤醒信号，返回信号通道与取消函数。
// 取消函数幂等，调用方必须执行（通常 defer），防止通道泄漏。
func (h *wakeupHub) Subscribe(userID string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	if h.subs[userID] == nil {
		h.subs[userID] = make(map[chan struct{}]struct{})
	}
	h.subs[userID][ch] = struct{}{}
	h.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			delete(h.subs[userID], ch)
			if len(h.subs[userID]) == 0 {
				delete(h.subs, userID)
			}
		})
	}
}
