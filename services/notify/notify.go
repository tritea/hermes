// Package notify 是通知域的业务（architecture.md 第 4 节方向表里的
// notify）：通知出站表的入队与分发（system-design 1.3、3.1 第 4 步）。
//
// 两个入队点：权限请求创建（services/requests，not_before = grace_until，
// 15 秒宽限）与提醒创建（services/notices，立即）。分发器是进程内的
// 一个 goroutine：轮询 pending 且 not_before 到期的行，按渠道送出
// （邮件摘要加链接、浏览器推送只含标题、Token 名与工具名），请求在
// 宽限期内已被处理的行取消，每用户每渠道每小时 30 条节流。
//
// 依赖：model、pkg（含 pkg/mail、pkg/webpush）。仓储与渠道接口在本包
// 定义，由 repository/outbox、repository/push、repository/user、
// repository/request、repository/notice 与 pkg 的驱动实现。
package notify

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/pkg/webpush"
)

// Transactor 把事务经 context 传播给仓储，由 repository.TxRunner 实现。
type Transactor interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// OutboxStore 是通知出站表的仓储能力，由 repository/outbox.Store 实现。
type OutboxStore interface {
	Enqueue(ctx context.Context, rows []model.NotificationOutbox) error
	ListDue(ctx context.Context, now time.Time, limit int) ([]model.NotificationOutbox, error)
	NextDueAt(ctx context.Context, now time.Time) (*time.Time, error)
	MarkSent(ctx context.Context, id string, at time.Time) (bool, error)
	MarkCancelled(ctx context.Context, id, reason string) (bool, error)
	CancelPendingByRef(ctx context.Context, userID, refType, refID, reason string) (int64, error)
	CancelPendingByRefKind(ctx context.Context, userID, refType, refID, kind, reason string) (int64, error)
	MarkSendFailed(ctx context.Context, id, errMsg string, maxAttempts int, retryAt time.Time) error
	CountSentSince(ctx context.Context, userID, channel string, since time.Time) (int64, error)
}

// SettingsReader 读属主设置：渠道开关按它判定。由 repository/user.Store 实现。
type SettingsReader interface {
	GetSettingsByUserID(ctx context.Context, userID string) (*model.UserSettings, error)
}

// UserReader 取用户行：邮件渠道需要收件地址。由 repository/user.Store 实现。
type UserReader interface {
	GetUserByID(ctx context.Context, userID string) (*model.User, error)
}

// RequestSource 取请求的通知源字段（状态、工具名、摘要、Token 名），
// 由 repository/request.Store 实现。
type RequestSource interface {
	GetRequestNotificationMeta(ctx context.Context, userID, requestID string) (*model.RequestNotificationMeta, error)
}

// NoticeSource 取提醒的通知源字段（标题），由 repository/notice.Store 实现。
type NoticeSource interface {
	GetNoticeNotificationMeta(ctx context.Context, userID, noticeID string) (*model.NoticeNotificationMeta, error)
}

// PushStore 是推送订阅的仓储能力，由 repository/push.Store 实现。
type PushStore interface {
	UpsertSubscription(ctx context.Context, sub *model.PushSubscription) (bool, error)
	DeleteSubscription(ctx context.Context, userID, endpoint string) (int64, error)
	ListActiveSubscriptions(ctx context.Context, userID string) ([]model.PushSubscription, error)
	DisableSubscription(ctx context.Context, endpoint string, at time.Time) error
}

// MailSender 是发信能力，由 pkg/mail.SMTPSender 实现，测试里换成记录型假渠道。
type MailSender interface {
	Send(ctx context.Context, msg mail.Message) error
}

// PushSender 是浏览器推送能力，由 pkg/webpush.Client 实现，
// 测试里换成记录型假渠道。
type PushSender interface {
	Send(ctx context.Context, sub webpush.Subscription, payload []byte) error
}

// AuditRecorder 是审计能力，由 services/audit.Recorder 实现。
type AuditRecorder interface {
	Record(ctx context.Context, entry model.AuditEntry) error
}

// Config 是构造参数。Clock、Outbox、Settings 必填；渠道实现（Mail、Push）
// 允许为 nil：nil 的渠道整体禁用（行入队后在分发时被取消，而不是永久
// 挂在队列里）。PushEnabled 报告 VAPID 配置是否齐全。
type Config struct {
	Clock       clock.Clock
	Outbox      OutboxStore
	Settings    SettingsReader
	Users       UserReader
	Requests    RequestSource
	Notices     NoticeSource
	PushSubs    PushStore
	Mail        MailSender
	Push        PushSender
	PushEnabled bool
	PublicURL   string
	Audit       AuditRecorder
	Log         *slog.Logger
}

// Service 是通知域服务。
type Service struct {
	clock       clock.Clock
	outbox      OutboxStore
	settings    SettingsReader
	users       UserReader
	requests    RequestSource
	notices     NoticeSource
	pushSubs    PushStore
	mail        MailSender
	push        PushSender
	pushEnabled bool
	publicURL   string
	audit       AuditRecorder
	log         *slog.Logger
}

// New 按配置构造服务。
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{
		clock:       cfg.Clock,
		outbox:      cfg.Outbox,
		settings:    cfg.Settings,
		users:       cfg.Users,
		requests:    cfg.Requests,
		notices:     cfg.Notices,
		pushSubs:    cfg.PushSubs,
		mail:        cfg.Mail,
		push:        cfg.Push,
		pushEnabled: cfg.PushEnabled,
		publicURL:   cfg.PublicURL,
		audit:       cfg.Audit,
		log:         cfg.Log,
	}
}

// 发送重试策略：最多 3 次尝试，第 n 次失败后等 n 分钟再试（1、2 分钟）。
// 持久队列的重试在重启后继续，不丢行（票 13 验收：出站表重启后继续处理）。
const (
	maxSendAttempts = 3
	retryBaseDelay  = time.Minute
)

// dispatchBatch 是分发器一轮最多处理的行数。
const dispatchBatch = 100

// newOutboxID 生成 UUIDv7；熵不足时退回 v4，不为这个拒绝一条通知。
func newOutboxID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}

// channelEnabled 报告一个渠道在用户设置里是否开启。
func channelEnabled(st *model.UserSettings, channel string) bool {
	if st == nil {
		return false
	}
	switch channel {
	case model.OutboxChannelEmail:
		return st.NotifyEmail
	case model.OutboxChannelPush:
		return st.NotifyPush
	}
	return false
}

// enqueueForRef 按用户设置把两个渠道的行写进出站表（system-design 3.1
// 第 4 步）：邮件开关决定 email 行；推送开关加上“已有可用订阅”决定
// push 行。经 context 加入调用方的事务（协作契约见 services/userfeed）。
func (s *Service) enqueueForRef(ctx context.Context, userID, kind, refType, refID string, notBefore time.Time) error {
	st, err := s.settings.GetSettingsByUserID(ctx, userID)
	if err != nil {
		return fmt.Errorf("failed to read settings for notification enqueue: %w", err)
	}
	now := s.clock.Now()
	var rows []model.NotificationOutbox
	if channelEnabled(st, model.OutboxChannelEmail) && s.mail != nil {
		rows = append(rows, model.NotificationOutbox{
			ID: newOutboxID(), UserID: userID,
			Channel: model.OutboxChannelEmail, Kind: kind,
			RefType: refType, RefID: refID,
			NotBefore: notBefore, Status: model.OutboxStatusPending,
			CreatedAt: now,
		})
	}
	if channelEnabled(st, model.OutboxChannelPush) && s.pushEnabled && s.push != nil && s.pushSubs != nil {
		subs, err := s.pushSubs.ListActiveSubscriptions(ctx, userID)
		if err != nil {
			return fmt.Errorf("failed to list push subscriptions for enqueue: %w", err)
		}
		if len(subs) > 0 {
			rows = append(rows, model.NotificationOutbox{
				ID: newOutboxID(), UserID: userID,
				Channel: model.OutboxChannelPush, Kind: kind,
				RefType: refType, RefID: refID,
				NotBefore: notBefore, Status: model.OutboxStatusPending,
				CreatedAt: now,
			})
		}
	}
	if len(rows) == 0 {
		return nil // 渠道全关：没有行，分发器也就无事可做
	}
	if err := s.outbox.Enqueue(ctx, rows); err != nil {
		return err
	}
	return nil
}

// EnqueueRequestNotification 入队一条权限请求的通知（system-design 3.1
// 第 4 步）：not_before 等于 grace_until——到期时分发器发现请求已不是
// pending 就取消这条通知（15 秒宽限）。
func (s *Service) EnqueueRequestNotification(ctx context.Context, userID, requestID string, notBefore time.Time) error {
	return s.enqueueForRef(ctx, userID, model.OutboxKindRequestPending,
		model.OutboxRefTypeRequest, requestID, notBefore)
}

// EnqueueNearTimeoutNotification 入队一条临近超时提醒（票 P2-03）：
// 与 request_pending 同源，kind 是 near_timeout，not_before 由调用方
// 取等待窗口结束前 60 秒。用户在设置里关掉临近超时提醒时不出行。
func (s *Service) EnqueueNearTimeoutNotification(ctx context.Context, userID, requestID string, notBefore time.Time) error {
	st, err := s.settings.GetSettingsByUserID(ctx, userID)
	if err != nil {
		return fmt.Errorf("failed to read settings for near-timeout notification: %w", err)
	}
	if st == nil || !st.NearTimeoutReminder {
		return nil
	}
	return s.enqueueForRef(ctx, userID, model.OutboxKindNearTimeout,
		model.OutboxRefTypeRequest, requestID, notBefore)
}

// CancelNearTimeoutNotification 取消一条还没发出的临近超时提醒（票 P2-03）：
// 请求先有结果时调用，只收 kind=near_timeout 的行，不动同源的其它通知。
func (s *Service) CancelNearTimeoutNotification(ctx context.Context, userID, requestID, reason string) error {
	_, err := s.outbox.CancelPendingByRefKind(ctx, userID,
		model.OutboxRefTypeRequest, requestID, model.OutboxKindNearTimeout, reason)
	return err
}

// EnqueueNoticeNotification 入队一条提醒的通知：提醒不需要等待，
// not_before 就是现在。
func (s *Service) EnqueueNoticeNotification(ctx context.Context, userID, noticeID string) error {
	return s.EnqueueNoticeNotificationAt(ctx, userID, noticeID, s.clock.Now())
}

// EnqueueNoticeNotificationAt 按给定时刻入队一条提醒的通知（票 02）：
// 值守模式下 not_before 是宽限结束或挂起结束（取较早者），指令续做时
// 还没发出的行会被取消。
func (s *Service) EnqueueNoticeNotificationAt(ctx context.Context, userID, noticeID string, notBefore time.Time) error {
	return s.enqueueForRef(ctx, userID, model.OutboxKindNoticeFinished,
		model.OutboxRefTypeNotice, noticeID, notBefore)
}

// CancelNoticeNotification 取消一条提醒还没发出的通知（票 02）：指令
// 续做或对端断开时调用。已发出的行不受影响（仓储的取消带 pending 守卫）。
func (s *Service) CancelNoticeNotification(ctx context.Context, userID, noticeID, reason string) error {
	_, err := s.outbox.CancelPendingByRef(ctx, userID, model.OutboxRefTypeNotice, noticeID, reason)
	return err
}
