package model

import "time"

// NotificationOutbox 是通知出站表的一行（system-design 1.3
// notification_outbox）：通知的持久化队列，分发器按渠道把到期的行送出。
// 行本身只有定位信息（kind/ref_type/ref_id），内容在发送时从源表重读，
// 所以表里没有载荷列——敏感内容不进队列表。
type NotificationOutbox struct {
	ID        string     `gorm:"column:id;primaryKey;size:36"`
	UserID    string     `gorm:"column:user_id;size:36;index;not null"`
	Channel   string     `gorm:"column:channel;size:16;not null"`
	Kind      string     `gorm:"column:kind;size:64;not null"`
	RefType   string     `gorm:"column:ref_type;size:32;not null;default:''"`
	RefID     string     `gorm:"column:ref_id;size:36;not null;default:''"`
	NotBefore time.Time  `gorm:"column:not_before;not null;index"`
	Status    string     `gorm:"column:status;size:16;not null;default:pending;index"`
	Attempts  int        `gorm:"column:attempts;not null;default:0"`
	LastError string     `gorm:"column:last_error;size:1000;not null;default:''"`
	SentAt    *time.Time `gorm:"column:sent_at"`
	CreatedAt time.Time  `gorm:"column:created_at;not null"`
}

// TableName 指定表名：notification_outbox（system-design 1.3），
// 不采用 GORM 的复数推断。
func (NotificationOutbox) TableName() string { return "notification_outbox" }

// 出站行状态的封闭词汇（system-design 1.3）。
const (
	// OutboxStatusPending 等待分发：not_before 到期后由分发器处理。
	OutboxStatusPending = "pending"
	// OutboxStatusSent 已发出。
	OutboxStatusSent = "sent"
	// OutboxStatusFailed 发送失败：重试次数用尽后的终态。
	OutboxStatusFailed = "failed"
	// OutboxStatusCancelled 已取消：请求在通知延迟内已解决、渠道被关闭
	// 或被节流丢弃。
	OutboxStatusCancelled = "cancelled"
)

// OutboxChannel 是通知渠道的封闭词汇（system-design 1.3）。网页与 API
// 是拉取，不走出站表；出站表只有主动送达的两个渠道。
const (
	OutboxChannelEmail = "email"
	OutboxChannelPush  = "push"
)

// ValidOutboxChannel 报告渠道是否在封闭词汇内。边界校验用。
func ValidOutboxChannel(channel string) bool {
	switch channel {
	case OutboxChannelEmail, OutboxChannelPush:
		return true
	}
	return false
}

// OutboxKind 是通知种类的封闭词汇：与邮件模板一一对应。
const (
	// OutboxKindRequestPending 权限请求等待处理（邮件模板 request_pending）。
	OutboxKindRequestPending = "request_pending"
	// OutboxKindNoticeFinished 一轮工作结束的提醒（邮件模板 notice_finished）。
	OutboxKindNoticeFinished = "notice_finished"
	// OutboxKindNearTimeout 请求临近超时的补发提醒（票 P2-03）：与
	// request_pending 同源，not_before 在等待窗口结束前 60 秒。
	OutboxKindNearTimeout = "near_timeout"
)

// OutboxRefType 是 ref 指向的源表。
const (
	OutboxRefTypeRequest = "request"
	OutboxRefTypeNotice  = "notice"
)

// NotificationThrottlePerHour 是每个用户每个渠道的通知节流阈值
// （system-design 第 4 节“通知节流”）：超出丢弃并写审计。
const NotificationThrottlePerHour = 30
