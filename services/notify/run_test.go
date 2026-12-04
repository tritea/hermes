// 分发循环的调度用例：有未到期行时下一次唤醒对准到期时刻（封顶轮询
// 周期），没有行时按轮询周期。
package notify

import (
	"context"
	"testing"
	"time"

	"git.podcode.net/podcode/hermes/model"
)

func TestNextWait_AlignedToNextDueRow(t *testing.T) {
	h := newHarness(t)
	h.clk.Advance(1 * time.Second)
	// 一条 2 秒后到期的行：等待时长应是 2 秒（不足一个轮询周期）。
	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now().Add(2*time.Second)); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	if got := h.svc.nextWait(context.Background()); got != 2*time.Second {
		t.Fatalf("期望 2s，得到 %v", got)
	}
	// 一条 1 小时后到期的行：等待时长封顶为轮询周期。
	h.outbox.rows = nil
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now().Add(time.Hour)); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	if got := h.svc.nextWait(context.Background()); got != pollInterval {
		t.Fatalf("期望封顶 %v，得到 %v", pollInterval, got)
	}
}

func TestNextWait_NoRowsPollInterval(t *testing.T) {
	h := newHarness(t)
	if got := h.svc.nextWait(context.Background()); got != pollInterval {
		t.Fatalf("无行时期望 %v，得到 %v", pollInterval, got)
	}
	// 到期时刻已过（不会出现，但防御）：按轮询周期。
	h.outbox.rows = []model.NotificationOutbox{{
		ID: "x", UserID: testUser, Channel: model.OutboxChannelEmail,
		NotBefore: h.clk.Now().Add(-time.Second), Status: model.OutboxStatusPending,
	}}
	if got := h.svc.nextWait(context.Background()); got != pollInterval {
		t.Fatalf("过期行期望 %v，得到 %v", pollInterval, got)
	}
}
