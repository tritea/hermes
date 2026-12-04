package testkit

import (
	"context"
	"sync"

	"git.podcode.net/podcode/hermes/pkg/webpush"
)

// PushRecorder 是记录型假推送渠道：实现 services/notify.PushSender，
// 记下每次调用的订阅与载荷，供断言“是否推送、载荷是什么”。
type PushRecorder struct {
	mu    sync.Mutex
	calls []PushCall
	gone  map[string]bool
	failN int
}

// PushCall 是一次推送调用的记录。
type PushCall struct {
	Subscription webpush.Subscription
	Payload      []byte
}

// NewPushRecorder 返回空的假推送渠道。
func NewPushRecorder() *PushRecorder {
	return &PushRecorder{gone: map[string]bool{}}
}

// Send 记下一次推送调用。gone 里的 endpoint 返回 ErrSubscriptionGone
// （断言 404/410 禁用订阅用）；failN 次调用按普通错误失败。
func (r *PushRecorder) Send(_ context.Context, sub webpush.Subscription, payload []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gone[sub.Endpoint] {
		return webpush.ErrSubscriptionGone
	}
	if r.failN > 0 {
		r.failN--
		return webpush.ErrSubscriptionGone
	}
	r.calls = append(r.calls, PushCall{Subscription: sub, Payload: append([]byte(nil), payload...)})
	return nil
}

// Sent 返回已发出的推送调用副本。
func (r *PushRecorder) Sent() []PushCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]PushCall, len(r.calls))
	copy(out, r.calls)
	return out
}

// MarkGone 把 endpoint 标成“推送端已 404/410”：下一次 Send 返回
// ErrSubscriptionGone。
func (r *PushRecorder) MarkGone(endpoint string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gone[endpoint] = true
}

// FailNext 让接下来 n 次调用失败（普通错误）。
func (r *PushRecorder) FailNext(n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failN = n
}

// Reset 清空记录。
func (r *PushRecorder) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = nil
}
