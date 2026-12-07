// Package notices 是提醒域的业务（architecture.md 第 4 节方向表里的 notify）：
// 提醒的创建、列表与已读标记。turn_finished 的创建由 services/turns 在
// §3.3 的提醒分支调用；turn_failed 与 permission_prompt_seen 由
// services/ingest 的提醒分支调用（票 P2-02）；列表与已读服务
// transports/http 的通知接口（api.md 第 7 节）。
//
// 依赖：model、pkg（含 pkg/realtime 总线）、services/userfeed（事件流写入）。
// 仓储接口在本包导出，由 repository/notice 实现；本包不接触 *gorm.DB。
package notices

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	"git.podcode.net/podcode/hermes/services"
)

// Transactor 把事务经 context 传播给仓储，由 repository.TxRunner 实现。
type Transactor interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// NoticeStore 是提醒的仓储能力，由 repository/notice.Store 实现。
// 全部方法带属主条件（ADR-0006）。
type NoticeStore interface {
	CreateNotice(ctx context.Context, n *model.Notice) error
	GetNoticeByID(ctx context.Context, userID, noticeID string) (*model.Notice, error)
	ListNoticesByUser(ctx context.Context, userID string, page, limit int) ([]model.Notice, int64, error)
	MarkNoticeRead(ctx context.Context, userID, noticeID string, at time.Time) (bool, error)
	MarkNoticeHoldEnded(ctx context.Context, userID, noticeID string, at time.Time) (bool, error)
}

// FeedAppender 是用户事件流的写入能力，由 services/userfeed.Service 实现。
type FeedAppender interface {
	Append(ctx context.Context, userID string, typ model.UserEventType, refID string, payload map[string]any) (model.UserEvent, error)
}

// NotificationEnqueuer 是通知出站表的入队与取消能力（票 13、票 02）：
// 提醒创建时与提醒行同事务写出站行（not_before 由调用方决定，值守模式
// 下是宽限或挂起结束时刻）；指令续做或对端断开时取消还没发出的行。
// 由 services/notify.Service 实现。
type NotificationEnqueuer interface {
	EnqueueNoticeNotificationAt(ctx context.Context, userID, noticeID string, notBefore time.Time) error
	CancelNoticeNotification(ctx context.Context, userID, noticeID, reason string) error
}

// PendingRequestReader 报告一个会话是否还有 pending 的请求（票 P2-02）：
// permission_prompt 提醒创建前先查一次，该会话已有 pending 请求就不重复
// 提醒。由 repository/pendingrequest.Store 实现。
type PendingRequestReader interface {
	HasPendingBySession(ctx context.Context, userID, sessionID string) (bool, error)
}

// Config 是构造参数。Clock、Tx、Store、Feed 必填；Bus、Notifications 与
// Pending 允许为 nil（不往总线发布 / 不写出站行 / 去重按没有 pending
// 处理——测试可省）。
type Config struct {
	Clock         clock.Clock
	Tx            Transactor
	Store         NoticeStore
	Feed          FeedAppender
	Bus           *realtime.Bus
	Notifications NotificationEnqueuer
	Pending       PendingRequestReader
	Log           *slog.Logger
}

// Service 是提醒域服务。
type Service struct {
	clock         clock.Clock
	tx            Transactor
	store         NoticeStore
	feed          FeedAppender
	bus           *realtime.Bus
	notifications NotificationEnqueuer
	pending       PendingRequestReader
	log           *slog.Logger
}

// New 按配置构造服务。
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{
		clock:         cfg.Clock,
		tx:            cfg.Tx,
		store:         cfg.Store,
		feed:          cfg.Feed,
		bus:           cfg.Bus,
		notifications: cfg.Notifications,
		pending:       cfg.Pending,
		log:           cfg.Log,
	}
}

// newNoticeID 生成 UUIDv7；熵不足时退回 v4，不为这个拒绝一条提醒。
func newNoticeID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}

// wrapNotFound 把仓储的 ErrNotFound 映射成 404（api.md 第 2 节）：
// 查不到、非属主一律 404，不泄露是否存在（ADR-0005）。
func wrapNotFound(err error) error {
	if errors.Is(err, model.ErrNotFound) {
		return services.NewError(404, model.CodeNotFound, "资源不存在，或不属于当前用户")
	}
	return err
}

// EndHold 结束一次值守挂起（ADR-0011）：用户从收件箱点“结束”时调用。
// 只接受一轮工作结束的提醒；把结束信号发到总线唤醒挂起循环（回空回应，
// Claude 停止本轮），并把提醒标为等待已结束（幂等）。总线不可用时只标
// 提醒——挂起循环会等到超时，不会误以为指令继续。
func (s *Service) EndHold(ctx context.Context, userID, noticeID string) error {
	row, err := s.store.GetNoticeByID(ctx, userID, noticeID)
	if err != nil {
		return wrapNotFound(err)
	}
	if row.Kind != model.NoticeKindTurnFinished {
		return services.NewError(409, model.CodeConflict, "只有一轮工作结束的提醒可以结束等待")
	}
	if s.bus != nil {
		s.bus.Publish(userID, realtime.Event{Type: realtime.EventStopHoldEnded, RefID: noticeID})
	}
	return s.MarkHoldEnded(ctx, userID, noticeID)
}

// noticesDefaultLimit 是分页参数缺省时的每页条数（传输层也有自己的
// 默认与上限，这里是服务层的兜底）。
const noticesDefaultLimit = 20

// List 分页取属主的提醒（api.md 第 7 节）：新的在前。
func (s *Service) List(ctx context.Context, userID string, page, limit int) ([]model.Notice, int64, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = noticesDefaultLimit
	}
	return s.store.ListNoticesByUser(ctx, userID, page, limit)
}

// Get 取属主的一条提醒（票 01，api.md 第 7 节）：详情接口的单条读取，
// 正文已解密。查不到或不属主一律 404，不泄露是否存在（ADR-0006）。
func (s *Service) Get(ctx context.Context, userID, noticeID string) (*model.Notice, error) {
	row, err := s.store.GetNoticeByID(ctx, userID, noticeID)
	if err != nil {
		return nil, wrapNotFound(err)
	}
	return row, nil
}

// MarkRead 标记属主的一条提醒已读（api.md 第 7 节）：幂等——已经读过的
// 再标一次仍成功；未知或非属主 404，不泄露是否存在。
func (s *Service) MarkRead(ctx context.Context, userID, noticeID string) (*model.Notice, error) {
	row, err := s.store.GetNoticeByID(ctx, userID, noticeID)
	if err != nil {
		return nil, wrapNotFound(err)
	}
	now := s.clock.Now()
	ok, err := s.store.MarkNoticeRead(ctx, userID, noticeID, now)
	if err != nil {
		return nil, fmt.Errorf("failed to mark notice read: %w", err)
	}
	if ok {
		row.ReadAt = ptrOf(now)
	}
	return row, nil
}

// MarkHoldEnded 把一条提醒标为“等待已结束”（ADR-0007、票 02）：值守
// 挂起到点时调用。标记是幂等的——已经标过的行不再改写。查不到、非属主
// 或已标记都不报错（收尾路径不能让一次上报失败）。
func (s *Service) MarkHoldEnded(ctx context.Context, userID, noticeID string) error {
	ok, err := s.store.MarkNoticeHoldEnded(ctx, userID, noticeID, s.clock.Now())
	if err != nil {
		return fmt.Errorf("failed to mark notice hold ended: %w", err)
	}
	if !ok {
		s.log.Debug("notice hold-ended marker missed", "notice_id", noticeID)
	}
	return nil
}

// CancelNotification 取消一条提醒还没发出的通知（票 02）：指令续做或
// 对端断开时调用。通知域不可用（nil）时无事可做；取消失败只返回错误，
// 由调用方决定是否进日志。
func (s *Service) CancelNotification(ctx context.Context, userID, noticeID, reason string) error {
	if s.notifications == nil {
		return nil
	}
	if err := s.notifications.CancelNoticeNotification(ctx, userID, noticeID, reason); err != nil {
		return fmt.Errorf("failed to cancel notice notification: %w", err)
	}
	return nil
}

// ptrOf 构造时间指针的小帮手。
func ptrOf(t time.Time) *time.Time { return &t }
