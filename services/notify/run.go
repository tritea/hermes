// run.go：分发器的循环。启动先分发一轮（system-design 3.8 第 4 步：
// 重启后 pending 的行继续处理，不丢），然后按固定间隔轮询，并在有未
// 到期的行时把下一次唤醒对准最近的到期时刻（到期通知不必等轮询栅格）。
// 时间一律取注入的时钟：测试推进假时钟即可驱动（testing.md 第 2 节）。
package notify

import (
	"context"
	"time"
)

// pollInterval 是分发器的常规轮询周期：通知延迟（grace_seconds，默认
// 15 秒）的三分之一，没有更近到期行时至多等这么久。
const pollInterval = 5 * time.Second

// Run 跑到 ctx 结束为止：启动先分发一轮，之后每轮结束取“下一次该醒的
// 时长”——出站表里有未到期行时对准最近的到期时刻，否则等一个轮询周期。
func (s *Service) Run(ctx context.Context) {
	_, _ = s.DispatchOnce(ctx)
	for {
		wait := s.nextWait(ctx)
		timer := s.clock.After(wait)
		select {
		case <-ctx.Done():
			return
		case <-timer:
			_, _ = s.DispatchOnce(ctx)
		}
	}
}

// nextWait 计算下一次唤醒的等待时长：出站表里有未到期的行时取到最近
// 一条到期的时间（封顶轮询周期）；没有行或取数失败按轮询周期。
func (s *Service) nextWait(ctx context.Context) time.Duration {
	next, err := s.outbox.NextDueAt(ctx, s.clock.Now())
	if err != nil || next == nil {
		return pollInterval
	}
	until := next.Sub(s.clock.Now())
	if until > 0 && until < pollInterval {
		return until
	}
	return pollInterval
}
