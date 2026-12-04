// 到期清理的后台循环（architecture.md 第 7 节“后台任务”）：
// 保留期清理每小时一次，遗留 pending 请求的 abandoned 兜底每分钟一次。
// 时间一律取注入的时钟，测试里推进假时钟即可驱动（testing.md 第 2 节）。
package app

import (
	"context"
	"log/slog"
	"time"

	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/config"
)

// 循环周期与兜底宽限（system-design 2.1“清理任务每分钟检查一次，只把
// wait_until 已过去超过 2 分钟却仍为 pending 的请求标为 abandoned”）。
const (
	cleanupInterval = time.Hour
	abandonInterval = time.Minute
	abandonGrace    = 2 * time.Minute
)

// RetentionStore 是到期清理的仓储能力，由 repository/cleanup.Store 实现。
// 方法名按表说清做什么：置空还是整行删（system-design 1.4）。
type RetentionStore interface {
	NullExpiredRequestContent(ctx context.Context, before time.Time) (int64, error)
	NullExpiredNoticeBodies(ctx context.Context, before time.Time) (int64, error)
	DeleteHookEventsBefore(ctx context.Context, before time.Time) (int64, error)
	DeleteUserEventsBefore(ctx context.Context, before time.Time) (int64, error)
	DeleteEndedSessionsBefore(ctx context.Context, before time.Time) (int64, error)
	DeleteAuditBefore(ctx context.Context, before time.Time) (int64, error)
	DeleteFinishedNotificationsBefore(ctx context.Context, before time.Time) (int64, error)
}

// AbandonStore 是遗留 pending 请求的兜底清理能力，
// 由 services/requests.Service 实现。
type AbandonStore interface {
	AbandonStaleRequests(ctx context.Context, olderThan time.Duration) (int64, error)
}

// Janitor 是到期清理的循环协程：单副本进程内的一个 goroutine。
type Janitor struct {
	clock     clock.Clock
	retention RetentionStore
	abandon   AbandonStore
	cfg       config.RetentionConfig
	log       *slog.Logger
}

// retentionDefaults 是保留期的部署默认值（system-design 1.4）：
// 内容与事件流 7 天、会话 30 天、审计 180 天。配置里的零值或负值按它兜底。
var retentionDefaults = config.RetentionConfig{
	Content:  config.DefaultRetentionContent,
	Events:   config.DefaultRetentionEvents,
	Sessions: config.DefaultRetentionSessions,
	Audit:    config.DefaultRetentionAudit,
}

// newJanitor 构造清理循环。配置里的非正值按部署默认值兜底：直接构造的
// Config（测试）可以带零值，清理不能因此把“还没到期”的数据清掉。
func newJanitor(clk clock.Clock, retention RetentionStore, abandon AbandonStore, cfg config.RetentionConfig, log *slog.Logger) *Janitor {
	if log == nil {
		log = slog.Default()
	}
	if cfg.Content <= 0 {
		cfg.Content = retentionDefaults.Content
	}
	if cfg.Events <= 0 {
		cfg.Events = retentionDefaults.Events
	}
	if cfg.Sessions <= 0 {
		cfg.Sessions = retentionDefaults.Sessions
	}
	if cfg.Audit <= 0 {
		cfg.Audit = retentionDefaults.Audit
	}
	return &Janitor{clock: clk, retention: retention, abandon: abandon, cfg: cfg, log: log}
}

// RetentionSummary 是一次保留期清理的结果：各表的受影响行数。
type RetentionSummary struct {
	NullRequestContent   int64
	NullNoticeBodies     int64
	DeletedHookEvents    int64
	DeletedUserEvents    int64
	DeletedSessions      int64
	DeletedAudit         int64
	DeletedNotifications int64
}

// Total 是全部表受影响行数之和（日志与测试断言用）。
func (s RetentionSummary) Total() int64 {
	return s.NullRequestContent + s.NullNoticeBodies +
		s.DeletedHookEvents + s.DeletedUserEvents +
		s.DeletedSessions + s.DeletedAudit +
		s.DeletedNotifications
}

// Run 跑到 ctx 结束为止：启动先清一遍（system-design 3.8 第 4 步），
// 然后按小时清保留期、按分钟兜底 abandoned。单个表失败只进日志，
// 不停循环（失败即退回：下一轮还会再来）。
func (j *Janitor) Run(ctx context.Context) {
	j.SweepRetention(ctx, j.clock.Now())
	j.SweepAbandoned(ctx)
	hourly := j.clock.After(cleanupInterval)
	minute := j.clock.After(abandonInterval)
	for {
		select {
		case <-ctx.Done():
			return
		case <-hourly:
			j.SweepRetention(ctx, j.clock.Now())
			hourly = j.clock.After(cleanupInterval)
		case <-minute:
			j.SweepAbandoned(ctx)
			minute = j.clock.After(abandonInterval)
		}
	}
}

// SweepRetention 按配置的保留期跑一遍全部表，返回各表受影响行数。
// before 是“现在减去保留期”：早于它的行就是到期数据。
func (j *Janitor) SweepRetention(ctx context.Context, now time.Time) RetentionSummary {
	var s RetentionSummary
	run := func(name string, fn func() (int64, error), dst *int64) {
		n, err := fn()
		if err != nil {
			j.log.Warn("retention cleanup failed", "table", name, "err", err)
			return
		}
		*dst = n
	}
	run("requests.content", func() (int64, error) {
		return j.retention.NullExpiredRequestContent(ctx, now.Add(-j.cfg.Content))
	}, &s.NullRequestContent)
	run("notices.body", func() (int64, error) {
		return j.retention.NullExpiredNoticeBodies(ctx, now.Add(-j.cfg.Content))
	}, &s.NullNoticeBodies)
	run("hook_events", func() (int64, error) {
		return j.retention.DeleteHookEventsBefore(ctx, now.Add(-j.cfg.Events))
	}, &s.DeletedHookEvents)
	run("user_events", func() (int64, error) {
		return j.retention.DeleteUserEventsBefore(ctx, now.Add(-j.cfg.Events))
	}, &s.DeletedUserEvents)
	run("claude_sessions", func() (int64, error) {
		return j.retention.DeleteEndedSessionsBefore(ctx, now.Add(-j.cfg.Sessions))
	}, &s.DeletedSessions)
	run("audit_log", func() (int64, error) {
		return j.retention.DeleteAuditBefore(ctx, now.Add(-j.cfg.Audit))
	}, &s.DeletedAudit)
	run("notification_outbox", func() (int64, error) {
		return j.retention.DeleteFinishedNotificationsBefore(ctx, now.Add(-j.cfg.Events))
	}, &s.DeletedNotifications)
	if s.Total() > 0 {
		j.log.Info("retention cleanup", "requests_content", s.NullRequestContent,
			"notice_bodies", s.NullNoticeBodies, "hook_events", s.DeletedHookEvents,
			"user_events", s.DeletedUserEvents, "sessions", s.DeletedSessions,
			"audit", s.DeletedAudit)
	}
	return s
}

// SweepAbandoned 把等待窗口已过去超过兜底宽限仍 pending 的请求标为
// abandoned。返回受影响的行数；失败只进日志。
func (j *Janitor) SweepAbandoned(ctx context.Context) int64 {
	if j.abandon == nil {
		return 0
	}
	n, err := j.abandon.AbandonStaleRequests(ctx, abandonGrace)
	if err != nil {
		j.log.Warn("abandoned sweep failed", "err", err)
		return 0
	}
	if n > 0 {
		j.log.Info("abandoned stale requests", "count", n)
	}
	return n
}
