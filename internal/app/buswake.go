package app

import (
	"sync"

	"git.podcode.net/podcode/hermes/pkg/realtime"
)

// busWake 把 pkg/realtime.Bus 的事件通道适配成 transports/http.WakeWaiter
// 的信号形态：总线投递的是事件（带 type/ref_id），长轮询只当唤醒信号用，
// 收到就重查数据库。每个订阅一条转发协程——长轮询数量有限（每用户 3 个），
// 成本可忽略；换多副本总线时这里换实现即可（architecture.md 第 10 节）。
type busWake struct {
	bus *realtime.Bus
}

// newBusWake 返回总线唤醒适配器。
func newBusWake(bus *realtime.Bus) busWake {
	return busWake{bus: bus}
}

// Subscribe 订阅属主的总线事件并转发成信号通道；取消时退订并停掉转发。
func (w busWake) Subscribe(userID string) (<-chan struct{}, func()) {
	sub := w.bus.Subscribe(userID)
	signals := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(signals)
		for {
			select {
			case <-sub.C:
				select {
				case signals <- struct{}{}:
				default:
				}
			case <-done:
				return
			}
		}
	}()
	var once sync.Once
	return signals, func() {
		once.Do(func() {
			close(done)
			sub.Close()
		})
	}
}
