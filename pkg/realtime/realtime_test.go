package realtime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSubscribePerUser 订阅按用户隔离：A 的事件不进 B 的通道。
func TestSubscribePerUser(t *testing.T) {
	bus := NewBus()
	a := bus.Subscribe("user-a")
	b := bus.Subscribe("user-b")

	bus.Publish("user-a", Event{Type: EventRequestCreated, RefID: "r1"})

	select {
	case ev := <-a.C:
		assert.Equal(t, EventRequestCreated, ev.Type)
		assert.Equal(t, "r1", ev.RefID)
	case <-time.After(time.Second):
		t.Fatal("A 应收到事件")
	}
	select {
	case ev := <-b.C:
		t.Fatalf("B 不该收到 A 的事件: %+v", ev)
	default:
	}
}

// TestPublishFanout 同一用户多个订阅者都收到。
func TestPublishFanout(t *testing.T) {
	bus := NewBus()
	s1 := bus.Subscribe("u")
	s2 := bus.Subscribe("u")
	bus.Publish("u", Event{Type: EventRequestUpdated, RefID: "r2"})
	for _, s := range []*Subscription{s1, s2} {
		select {
		case ev := <-s.C:
			assert.Equal(t, "r2", ev.RefID)
		case <-time.After(time.Second):
			t.Fatal("订阅者应收到事件")
		}
	}
}

// TestCloseStopsDelivery 退订后不再收到事件。
func TestCloseStopsDelivery(t *testing.T) {
	bus := NewBus()
	s := bus.Subscribe("u")
	s.Close()
	bus.Publish("u", Event{Type: EventRequestCreated, RefID: "r3"})
	select {
	case ev := <-s.C:
		t.Fatalf("退订后不该收到事件: %+v", ev)
	default:
	}
}

// TestSlowConsumerDropOldest 缓冲满时丢最旧的一条：发布方不阻塞，
// 总量不超过缓冲上限，最后一条事件仍在队尾。
func TestSlowConsumerDropOldest(t *testing.T) {
	bus := NewBus()
	s := bus.Subscribe("u")
	for i := 0; i < subscriberBuffer+10; i++ {
		bus.Publish("u", Event{Type: EventRequestUpdated, RefID: "r"})
	}
	require.Equal(t, subscriberBuffer, len(s.ch), "缓冲保持满")
	// 再发一条：缓冲满丢最旧，这条进队尾。
	bus.Publish("u", Event{Type: EventRequestCreated, RefID: "latest"})
	var got Event
	for i := 0; i < subscriberBuffer; i++ {
		got = <-s.C
	}
	assert.Equal(t, "latest", got.RefID, "最后一条保留在队尾")
}
