// Package userfeed 是用户事件流域的业务：把事件按用户写入 user_events
// 并分配严格递增的序号（system-design 第 4 节事件序号），供长轮询按
// 游标增量读取（system-design 3.6）。
//
// 与事件生产方的协作契约（工单 07 及以后的所有生产方）：
//   - 写事件一律调用 Append(ctx, userID, type, refID, payload)。要与自己
//     的其它写入原子生效时，把它放进你自己的事务（Transactor 经 context
//     传播，Append 会自动加入外层事务）。
//   - payload 必须是摘要视图：不含加密字段与任何敏感内容（工单 12 验收）。
//     本包按原样存储，不做脱敏。
//   - 唤醒等待中的长轮询：Append 自己开启事务时（写入随本次调用提交）
//     自动唤醒本包的等待者，并往事件总线（Config.Bus，pkg/realtime）发
//     一条同型事件；加入外层事务时写入要等外层提交，唤醒由提交方在
//     提交后往总线发布——总线的发布点在生产方。等待一方订阅总线
//     （transports/http 的长轮询经装配注入）。
//
// 仓储接口在本包定义，由 repository/userfeed 实现；本包不接触 *gorm.DB。
package userfeed

import (
	"context"
	"fmt"
	"log/slog"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
	"git.podcode.net/podcode/hermes/pkg/realtime"
)

// Transactor 把事务经 context 传播给仓储，由 repository.TxRunner 实现。
type Transactor interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// UserEventStore 是用户事件流的仓储能力，由 repository/userfeed.Store 实现。
type UserEventStore interface {
	// AppendUserEvent 在同一事务里分配序号并写入，回填 Seq。
	AppendUserEvent(ctx context.Context, ev *model.UserEvent) error
	// ListUserEventsSince 取属主大于 cursor 的事件，按 seq 升序，最多 limit 条。
	ListUserEventsSince(ctx context.Context, userID string, cursor int64, limit int) ([]model.UserEvent, error)
}

// Config 是构造参数。Clock、Tx、Events 必填；Log 允许为 nil，
// 用 slog.Default()；Bus 允许为 nil（不往总线发布，只唤醒内置等待者）。
type Config struct {
	Clock  clock.Clock
	Tx     Transactor
	Events UserEventStore
	Bus    *realtime.Bus // 与生产方共用同一实例（装配层只建一个）
	Log    *slog.Logger
}

// Service 是用户事件流域服务：写入（Append）与读取（Since、Subscribe）。
type Service struct {
	clock  clock.Clock
	tx     Transactor
	events UserEventStore
	bus    *realtime.Bus
	wake   *wakeupHub
	log    *slog.Logger
}

// New 按配置构造服务。
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{
		clock:  cfg.Clock,
		tx:     cfg.Tx,
		events: cfg.Events,
		bus:    cfg.Bus,
		wake:   newWakeupHub(),
		log:    cfg.Log,
	}
}

// Append 写入一条用户事件：在同一事务里分配序号并写入（并发上报下
// 不重不漏），返回带序号的完整事件。payload 为 nil 时存空对象。
// 写入随本次调用提交时立即唤醒等待中的长轮询；加入外层事务时不唤醒，
// 由提交方在提交后发布（见包注释的协作契约）。
func (s *Service) Append(ctx context.Context, userID string, typ model.UserEventType, refID string, payload map[string]any) (model.UserEvent, error) {
	if !model.ValidUserEventType(string(typ)) {
		return model.UserEvent{}, fmt.Errorf("user event type %q 不在封闭词汇内", typ)
	}
	body := payload
	if body == nil {
		body = map[string]any{}
	}
	ev := model.UserEvent{
		UserID:    userID,
		Type:      string(typ),
		RefID:     refID,
		Payload:   body,
		CreatedAt: s.clock.Now(),
	}
	// 事件行要与生产方的其它写入（请求、指令等）原子生效：加入外层
	// 事务；没有外层就自己开一个，序号分配与写入仍在同一事务里。
	ownsTx := !dbtx.HasTx(ctx)
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		return s.events.AppendUserEvent(ctx, &ev)
	})
	if err != nil {
		return model.UserEvent{}, fmt.Errorf("failed to append user event: %w", err)
	}
	if ownsTx {
		s.wake.Publish(userID)
		if s.bus != nil {
			s.bus.Publish(userID, realtime.Event{Type: ev.Type, RefID: ev.RefID})
		}
	}
	return ev, nil
}

// Since 取属主大于 cursor 的事件，按 seq 升序，最多 limit 条。
func (s *Service) Since(ctx context.Context, userID string, cursor int64, limit int) ([]model.UserEvent, error) {
	rows, err := s.events.ListUserEventsSince(ctx, userID, cursor, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to read user events since %d: %w", cursor, err)
	}
	return rows, nil
}

// Subscribe 订阅属主的唤醒信号：Append 提交（或提交方发布）后收到。
// 返回的取消函数必须由调用方执行（通常 defer），防止通道泄漏。
func (s *Service) Subscribe(userID string) (<-chan struct{}, func()) {
	return s.wake.Subscribe(userID)
}
