// Package realtime 是进程内事件总线：按用户发布信号，唤醒长轮询与
// 挂起调用的等待循环（architecture.md 第 2 节）。
//
// 慢消费者语义（票 07 选型）：每个订阅者一条带缓冲的通道；Publish 永不
// 阻塞，缓冲满时丢最旧的一条再入队（drop-oldest）。理由：本总线的消费
// 者把事件当“唤醒信号”而不是“载荷”——挂起循环醒来后重读数据库里的
// 权威状态（决策落库在先），长轮询（票 12）按游标先查库，丢一条最多
// 延迟到下一个唤醒，不会丢权威状态。等待窗口计时器是挂起循环的兜底。
package realtime

import "sync"

// subscriberBuffer 是每个订阅者通道的缓冲条数。
const subscriberBuffer = 128

// Event 是总线事件：type 是 api.md 第 9 节事件流词汇里的一个值，refID
// 指向相关资源。事件只带定位信息，不带载荷——消费者重读权威状态。
// Payload 是 bus-only 事件的可选载荷（票 07 的 agent.delta）：定位型事件
// 不带（消费方重读权威状态）；实时增量是易失信号，没有权威状态可重读，
// 载荷随事件走。发布后调用方不得再改 Payload（不可变约定，订阅者只读）。
type Event struct {
	Type    string
	RefID   string
	Payload map[string]any
}

// 事件类型的封闭词汇（api.md 第 9 节）。
const (
	EventRequestCreated = "request.created"
	EventRequestUpdated = "request.updated"
	// EventStopHoldEnded 用户在收件箱结束一次值守挂起（ADR-0011）：只走
	// 进程内总线，唤醒挂起循环回空回应，不进用户事件流。
	EventStopHoldEnded = "stop.hold_ended"
)

// Bus 是进程内总线。零值不可用，用 NewBus 构造。
type Bus struct {
	mu   sync.Mutex
	subs map[string]map[*Subscription]struct{}
}

// NewBus 返回空总线。
func NewBus() *Bus {
	return &Bus{subs: map[string]map[*Subscription]struct{}{}}
}

// Subscription 是一个用户的订阅。C 只读；Close 退订。
type Subscription struct {
	C      <-chan Event
	ch     chan Event
	userID string
	bus    *Bus
}

// Subscribe 订阅一个用户的事件通道。每个订阅者独立缓冲。
func (b *Bus) Subscribe(userID string) *Subscription {
	sub := &Subscription{ch: make(chan Event, subscriberBuffer), userID: userID, bus: b}
	sub.C = sub.ch
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.subs[userID] == nil {
		b.subs[userID] = map[*Subscription]struct{}{}
	}
	b.subs[userID][sub] = struct{}{}
	return sub
}

// Close 退订：此后不再收到事件。通道里已有的积压不再补送。
func (s *Subscription) Close() {
	s.bus.mu.Lock()
	defer s.bus.mu.Unlock()
	if subs, ok := s.bus.subs[s.userID]; ok {
		delete(subs, s)
		if len(subs) == 0 {
			delete(s.bus.subs, s.userID)
		}
	}
}

// Publish 向一个用户的全部订阅者投递事件：非阻塞；缓冲满时丢该订阅者
// 最旧的一条，保证发布方不被慢消费者拖住。
func (b *Bus) Publish(userID string, ev Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for sub := range b.subs[userID] {
		select {
		case sub.ch <- ev:
		default:
			// 慢消费者：丢最旧的一条再入队。
			select {
			case <-sub.ch:
			default:
			}
			select {
			case sub.ch <- ev:
			default:
			}
		}
	}
}

// EventInstructionUpdated 指令状态有变化：入队、撤销、送达与过期都发
// （api.md 第 9 节，payload 是指令对象）。
const EventInstructionUpdated = "instruction.updated"

// EventNoticeCreated 新提醒（api.md 第 9 节，payload 是提醒的摘要视图，
// 不含加密的正文）。追问窗口的挂起循环也订阅它——同一总线上
// instruction.updated 的唤醒一样用。
const EventNoticeCreated = "notice.created"

// EventAgentDelta 远程代理会话的实时增量（票 07）：bus-only 事件——不落
// user_events、不占事件 seq 序列，由长轮询的透传旁路立即投递给前端；终稿
// 由 agent.message 权威落库，断线/重连不补发 delta。
const EventAgentDelta = "agent.delta"

// EventAgentMessageRejected / EventAgentSessionRejected 是代理拒绝的唤醒
// 信号（票 27）：与 agent.message 同一模式——权威载荷已落 user_events，
// 这里只唤醒长轮询立即重查。事件类型字符串与 model.UserEventType 同值。
const (
	EventAgentMessageRejected = "agent.message_rejected"
	EventAgentSessionRejected = "agent.session_rejected"
)

// EventAgentSessionEnded 是服务端主动结束的唤醒信号（票 35）：代理下线把
// 该 Token 名下未结束的行标 ended 后逐行发布——权威载荷已落 user_events，
// 这里只唤醒长轮询立即重查。事件类型字符串与 model.UserEventType 同值。
const EventAgentSessionEnded = "agent.session_ended"
