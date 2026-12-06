// notify 用例（票 13 验收）：假时钟驱动分发——宽限延迟后送出、宽限期内
// 已解决的请求取消、失败按尝试次数重试到终态、节流取消并写审计、渠道
// 开关生效、推送载荷只含标题/Token 名/工具名、404/410 禁用订阅。
package notify

import (
	"context"
	"errors"
	"sync"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/pkg/webpush"
)

// fakeOutbox 把出站行放内存里，按仓储语义记录状态变化。Run 循环在别的
// goroutine 调它，全部访问经 mu 保护（-race）。
type fakeOutbox struct {
	mu     sync.Mutex
	rows   []model.NotificationOutbox
	onSent func(row model.NotificationOutbox)
}

func (f *fakeOutbox) Enqueue(_ context.Context, rows []model.NotificationOutbox) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows = append(f.rows, rows...)
	return nil
}

func (f *fakeOutbox) ListDue(_ context.Context, now time.Time, limit int) ([]model.NotificationOutbox, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var due []model.NotificationOutbox
	for _, row := range f.rows {
		if row.Status == model.OutboxStatusPending && !row.NotBefore.After(now) {
			due = append(due, row)
			if len(due) >= limit {
				break
			}
		}
	}
	return due, nil
}

func (f *fakeOutbox) MarkSent(_ context.Context, id string, at time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.rows {
		if f.rows[i].ID == id && f.rows[i].Status == model.OutboxStatusPending {
			f.rows[i].Status = model.OutboxStatusSent
			atCopy := at
			f.rows[i].SentAt = &atCopy
			f.rows[i].Attempts++
			if f.onSent != nil {
				f.onSent(f.rows[i])
			}
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeOutbox) MarkCancelled(_ context.Context, id, reason string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.rows {
		if f.rows[i].ID == id && f.rows[i].Status == model.OutboxStatusPending {
			f.rows[i].Status = model.OutboxStatusCancelled
			f.rows[i].LastError = reason
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeOutbox) CancelPendingByRef(_ context.Context, userID, refType, refID, reason string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int64
	for i := range f.rows {
		row := &f.rows[i]
		if row.UserID == userID && row.RefType == refType && row.RefID == refID &&
			row.Status == model.OutboxStatusPending {
			row.Status = model.OutboxStatusCancelled
			row.LastError = reason
			n++
		}
	}
	return n, nil
}

// CancelPendingByRefKind 只取消同源对象某一类还没发出的行（P2-03 临近
// 超时提醒的按类取消）。
func (f *fakeOutbox) CancelPendingByRefKind(_ context.Context, userID, refType, refID, kind, reason string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int64
	for i := range f.rows {
		row := &f.rows[i]
		if row.UserID == userID && row.RefType == refType && row.RefID == refID &&
			row.Kind == kind && row.Status == model.OutboxStatusPending {
			row.Status = model.OutboxStatusCancelled
			row.LastError = reason
			n++
		}
	}
	return n, nil
}

func (f *fakeOutbox) MarkSendFailed(_ context.Context, id, errMsg string, maxAttempts int, retryAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.rows {
		if f.rows[i].ID != id || f.rows[i].Status != model.OutboxStatusPending {
			continue
		}
		f.rows[i].Attempts++
		f.rows[i].LastError = errMsg
		if f.rows[i].Attempts >= maxAttempts {
			f.rows[i].Status = model.OutboxStatusFailed
		} else {
			f.rows[i].NotBefore = retryAt
		}
		return nil
	}
	return nil
}

func (f *fakeOutbox) NextDueAt(_ context.Context, now time.Time) (*time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var best *time.Time
	for _, row := range f.rows {
		if row.Status != model.OutboxStatusPending || !row.NotBefore.After(now) {
			continue
		}
		if best == nil || row.NotBefore.Before(*best) {
			at := row.NotBefore
			best = &at
		}
	}
	return best, nil
}

func (f *fakeOutbox) CountSentSince(_ context.Context, userID, channel string, since time.Time) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int64
	for _, row := range f.rows {
		if row.UserID == userID && row.Channel == channel &&
			row.Status == model.OutboxStatusSent && row.SentAt != nil && !row.SentAt.Before(since) {
			n++
		}
	}
	return n, nil
}

func (f *fakeOutbox) byID(id string) (model.NotificationOutbox, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range f.rows {
		if row.ID == id {
			return row, true
		}
	}
	return model.NotificationOutbox{}, false
}

// fakeSettings 按用户返回预设设置；未配置的用户返回全关的默认行。
type fakeSettings struct {
	byUser map[string]*model.UserSettings
}

func (f fakeSettings) GetSettingsByUserID(_ context.Context, userID string) (*model.UserSettings, error) {
	if st, ok := f.byUser[userID]; ok {
		return st, nil
	}
	return &model.UserSettings{}, nil
}

// fakeUsers 返回预设用户；没有的报 ErrNotFound。
type fakeUsers struct{ byID map[string]*model.User }

func (f fakeUsers) GetUserByID(_ context.Context, userID string) (*model.User, error) {
	if u, ok := f.byID[userID]; ok {
		return u, nil
	}
	return nil, errors.New("user gone")
}

// fakeRequests 返回预设的请求通知源字段。
type fakeRequests struct {
	byID map[string]*model.RequestNotificationMeta
}

func (f fakeRequests) GetRequestNotificationMeta(_ context.Context, _, requestID string) (*model.RequestNotificationMeta, error) {
	if m, ok := f.byID[requestID]; ok {
		return m, nil
	}
	return nil, model.ErrNotFound
}

// fakeNotices 返回预设的提醒通知源字段。
type fakeNotices struct {
	byID map[string]*model.NoticeNotificationMeta
}

func (f fakeNotices) GetNoticeNotificationMeta(_ context.Context, _, noticeID string) (*model.NoticeNotificationMeta, error) {
	if m, ok := f.byID[noticeID]; ok {
		return m, nil
	}
	return nil, model.ErrNotFound
}

// fakeMail 记录发信调用，可配置失败。分发在别的 goroutine 调它。
type fakeMail struct {
	mu       sync.Mutex
	messages []mail.Message
	failN    int
}

func (f *fakeMail) Send(_ context.Context, msg mail.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failN > 0 {
		f.failN--
		return errors.New("smtp down")
	}
	f.messages = append(f.messages, msg)
	return nil
}

// sent 返回已发出的邮件数（测试 goroutine 读取用）。
func (f *fakeMail) sent() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.messages)
}

// fakePush 记录推送调用，按 endpoint 配置失败形态。分发在别的 goroutine 调它。
type fakePush struct {
	mu      sync.Mutex
	sent    []pushCall
	gone    map[string]bool
	failAll bool
}

type pushCall struct {
	sub     webpush.Subscription
	payload []byte
}

func (f *fakePush) Send(_ context.Context, sub webpush.Subscription, payload []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gone[sub.Endpoint] {
		return webpush.ErrSubscriptionGone
	}
	if f.failAll {
		return errors.New("push endpoint down")
	}
	f.sent = append(f.sent, pushCall{sub: sub, payload: payload})
	return nil
}

// fakePushSubs 返回预设订阅，记录禁用；upsert/delete 记录调用。
type fakePushSubs struct {
	subs     map[string][]model.PushSubscription
	disabled []string
	upserted []*model.PushSubscription
	deleted  []string
	deleteN  int64
	takenErr error
}

func (f *fakePushSubs) ListActiveSubscriptions(_ context.Context, userID string) ([]model.PushSubscription, error) {
	return f.subs[userID], nil
}

func (f *fakePushSubs) UpsertSubscription(_ context.Context, sub *model.PushSubscription) (bool, error) {
	// endpoint 全局唯一：跨用户查找（别人的 endpoint → ErrEndpointTaken）。
	for _, owned := range f.subs {
		for _, existing := range owned {
			if existing.Endpoint == sub.Endpoint {
				if existing.UserID != sub.UserID && f.takenErr != nil {
					return false, f.takenErr
				}
				return false, nil
			}
		}
	}
	f.upserted = append(f.upserted, sub)
	return true, nil
}

func (f *fakePushSubs) DeleteSubscription(_ context.Context, _, endpoint string) (int64, error) {
	f.deleted = append(f.deleted, endpoint)
	return f.deleteN, nil
}

func (f *fakePushSubs) DisableSubscription(_ context.Context, endpoint string, _ time.Time) error {
	f.disabled = append(f.disabled, endpoint)
	return nil
}

// fakeAudit 记录审计条目。
type fakeAudit struct{ entries []model.AuditEntry }

func (f *fakeAudit) Record(_ context.Context, entry model.AuditEntry) error {
	f.entries = append(f.entries, entry)
	return nil
}
