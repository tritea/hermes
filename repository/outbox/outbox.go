// Package outbox 是通知出站表的数据访问（GORM，system-design 1.3）。
// 出站表是通知的持久化队列：分发器轮询 pending 且 not_before 到期的行，
// 逐行送出并把结果写回。全部状态更新都带 status='pending' 的守卫——
// 分发器是单副本 goroutine，守卫只为幂等兜底，不参与并发协调。
package outbox

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// Store 是通知出站表的仓储实现。
type Store struct {
	db *gorm.DB
}

// NewStore 返回仓储实现。
func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

// Enqueue 批量插入出站行：调用方（services/notify）按用户设置决定
// 哪些渠道成行。经 context 加入调用方的事务，通知与源表的写入原子生效。
func (s *Store) Enqueue(ctx context.Context, rows []model.NotificationOutbox) error {
	if len(rows) == 0 {
		return nil
	}
	if err := dbtx.From(ctx, s.db).Create(&rows).Error; err != nil {
		return fmt.Errorf("failed to enqueue notifications: %w", err)
	}
	return nil
}

// ListDue 取 pending 且 not_before 已到的行，按 not_before 升序最多
// limit 条（system-design 3.1 第 4 步：到期时分发器发现并处理）。
func (s *Store) ListDue(ctx context.Context, now time.Time, limit int) ([]model.NotificationOutbox, error) {
	var rows []model.NotificationOutbox
	err := dbtx.From(ctx, s.db).
		Where("status = ? AND not_before <= ?", model.OutboxStatusPending, now).
		Order("not_before ASC").
		Limit(limit).
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list due notifications: %w", err)
	}
	return rows, nil
}

// MarkSent 把一行标为已发出：sent_at 记发送时间，attempts 加一。
// 守卫 status='pending'：已取消的行不再翻成 sent。
func (s *Store) MarkSent(ctx context.Context, id string, at time.Time) (bool, error) {
	result := dbtx.From(ctx, s.db).Model(&model.NotificationOutbox{}).
		Where("id = ? AND status = ?", id, model.OutboxStatusPending).
		Updates(map[string]any{
			"status":   model.OutboxStatusSent,
			"sent_at":  at,
			"attempts": gorm.Expr("attempts + 1"),
		})
	if err := result.Error; err != nil {
		return false, fmt.Errorf("failed to mark notification sent: %w", err)
	}
	return result.RowsAffected > 0, nil
}

// MarkCancelled 把一行标为取消，reason 进 last_error（为什么没发出去，
// 排障要看）。守卫 status='pending'：终态不可再变。
func (s *Store) MarkCancelled(ctx context.Context, id, reason string) (bool, error) {
	result := dbtx.From(ctx, s.db).Model(&model.NotificationOutbox{}).
		Where("id = ? AND status = ?", id, model.OutboxStatusPending).
		Updates(map[string]any{
			"status":     model.OutboxStatusCancelled,
			"last_error": reason,
		})
	if err := result.Error; err != nil {
		return false, fmt.Errorf("failed to cancel notification: %w", err)
	}
	return result.RowsAffected > 0, nil
}

// CancelPendingByRef 取消一个源对象全部还没发出的行（票 02）：值守
// 挂起被指令续做或对端断开打断时，提醒的通知不应再发。返回取消的行数；
// 终态行不动（status='pending' 守卫）。
func (s *Store) CancelPendingByRef(ctx context.Context, userID, refType, refID, reason string) (int64, error) {
	result := dbtx.From(ctx, s.db).Model(&model.NotificationOutbox{}).
		Where("user_id = ? AND ref_type = ? AND ref_id = ? AND status = ?",
			userID, refType, refID, model.OutboxStatusPending).
		Updates(map[string]any{
			"status":     model.OutboxStatusCancelled,
			"last_error": reason,
		})
	if result.Error != nil {
		return 0, fmt.Errorf("failed to cancel pending notifications: %w", result.Error)
	}
	return result.RowsAffected, nil
}

// CancelPendingByRefKind 取消一个源对象某一类还没发出的行（票 P2-03）：
// 请求已结束时只收掉临近超时提醒，不动同源的其它通知。返回取消的行数；
// 终态行不动（status='pending' 守卫）。
func (s *Store) CancelPendingByRefKind(ctx context.Context, userID, refType, refID, kind, reason string) (int64, error) {
	result := dbtx.From(ctx, s.db).Model(&model.NotificationOutbox{}).
		Where("user_id = ? AND ref_type = ? AND ref_id = ? AND kind = ? AND status = ?",
			userID, refType, refID, kind, model.OutboxStatusPending).
		Updates(map[string]any{
			"status":     model.OutboxStatusCancelled,
			"last_error": reason,
		})
	if result.Error != nil {
		return 0, fmt.Errorf("failed to cancel pending notifications: %w", result.Error)
	}
	return result.RowsAffected, nil
}

// MarkSendFailed 记一次发送失败：attempts 加一、last_error 记原因。
// 重试次数未到上限时行保持 pending 并把 not_before 推到下一次重试时刻
// （持久队列的重试：不丢），到上限时标为 failed（终态）。
// maxAttempts 由调用方（services/notify）定，仓储只管写。
func (s *Store) MarkSendFailed(ctx context.Context, id, errMsg string, maxAttempts int, retryAt time.Time) error {
	result := dbtx.From(ctx, s.db).Model(&model.NotificationOutbox{}).
		Where("id = ? AND status = ?", id, model.OutboxStatusPending).
		Updates(map[string]any{
			"attempts":   gorm.Expr("attempts + 1"),
			"last_error": truncateError(errMsg),
			"status":     gorm.Expr("CASE WHEN attempts + 1 >= ? THEN ? ELSE ? END", maxAttempts, model.OutboxStatusFailed, model.OutboxStatusPending),
			"not_before": gorm.Expr("CASE WHEN attempts + 1 >= ? THEN not_before ELSE ? END", maxAttempts, retryAt),
		})
	if err := result.Error; err != nil {
		return fmt.Errorf("failed to mark notification failed: %w", err)
	}
	return nil
}

// CountSentSince 数一个用户一个渠道在 since 之后发出的通知条数：
// 分发器的节流阈值按它算（system-design 第 4 节“通知节流”）。
func (s *Store) CountSentSince(ctx context.Context, userID, channel string, since time.Time) (int64, error) {
	var n int64
	err := dbtx.From(ctx, s.db).Model(&model.NotificationOutbox{}).
		Where("user_id = ? AND channel = ? AND status = ? AND sent_at >= ?", userID, channel, model.OutboxStatusSent, since).
		Count(&n).Error
	if err != nil {
		return 0, fmt.Errorf("failed to count sent notifications: %w", err)
	}
	return n, nil
}

// truncateError 把错误说明截到列宽以内（last_error 列 1000 字符），
// 包一层省略号标记截断。
func truncateError(msg string) string {
	const limit = 1000
	runes := []rune(msg)
	if len(runes) <= limit {
		return msg
	}
	return string(runes[:limit-3]) + "..."
}

// NextDueAt 取最近的未到期出站行的 not_before：分发器把下一次唤醒
// 对准它（到期通知不必等轮询栅格）。没有 pending 行时返回 nil。
func (s *Store) NextDueAt(ctx context.Context, now time.Time) (*time.Time, error) {
	var row model.NotificationOutbox
	err := dbtx.From(ctx, s.db).
		Where("status = ? AND not_before > ?", model.OutboxStatusPending, now).
		Order("not_before ASC").
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read next due notification: %w", err)
	}
	at := row.NotBefore
	return &at, nil
}
