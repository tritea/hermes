// Package cleanup 是到期清理的数据访问（system-design 1.4 保留期）：
// 到期的加密内容置空（元数据保留），到期的事件流、会话与审计记录整行
// 删除。清理读不到请求 context 里的任何东西，也不经属主条件——它是
// 全表按时长的维护路径（architecture.md 第 7 节“后台任务”）。
package cleanup

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
)

// Store 是到期清理的仓储实现。
type Store struct {
	db *gorm.DB
}

// NewStore 返回仓储实现。
func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

// NullExpiredRequestContent 把保留期已过的请求的三个加密列置空：
// 正文、决策附言与答案按“到期置空，元数据保留”（system-design 1.4）。
// 已置空（NULL 或零长度）的行不重复命中，幂等。返回受影响的行数。
func (s *Store) NullExpiredRequestContent(ctx context.Context, before time.Time) (int64, error) {
	q := s.db.Model(&model.Request{}).
		Where("created_at < ?", before).
		Where("(content IS NOT NULL AND length(content) > 0) OR " +
			"(decision_message IS NOT NULL AND length(decision_message) > 0) OR " +
			"(answers IS NOT NULL AND length(answers) > 0)").
		Updates(map[string]any{
			"content":          nil,
			"decision_message": nil,
			"answers":          nil,
		})
	if err := q.Error; err != nil {
		return 0, fmt.Errorf("failed to null expired request content: %w", err)
	}
	return q.RowsAffected, nil
}

// NullExpiredNoticeBodies 把保留期已过的提醒正文置空，行与元数据保留。
// 返回受影响的行数。
func (s *Store) NullExpiredNoticeBodies(ctx context.Context, before time.Time) (int64, error) {
	q := s.db.Model(&model.Notice{}).
		Where("created_at < ?", before).
		Where("body IS NOT NULL AND length(body) > 0").
		Update("body", nil)
	if err := q.Error; err != nil {
		return 0, fmt.Errorf("failed to null expired notice bodies: %w", err)
	}
	return q.RowsAffected, nil
}

// DeleteHookEventsBefore 删除保留期已过的入口记录（只存元数据，整行删）。
func (s *Store) DeleteHookEventsBefore(ctx context.Context, before time.Time) (int64, error) {
	q := s.db.Where("created_at < ?", before).Delete(&model.HookEvent{})
	if err := q.Error; err != nil {
		return 0, fmt.Errorf("failed to delete expired hook events: %w", err)
	}
	return q.RowsAffected, nil
}

// DeleteUserEventsBefore 删除保留期已过的用户事件流条目。
func (s *Store) DeleteUserEventsBefore(ctx context.Context, before time.Time) (int64, error) {
	q := s.db.Where("created_at < ?", before).Delete(&model.UserEvent{})
	if err := q.Error; err != nil {
		return 0, fmt.Errorf("failed to delete expired user events: %w", err)
	}
	return q.RowsAffected, nil
}

// DeleteEndedSessionsBefore 删除保留期已过的已结束（ended）或不活跃
// （idle）会话：会话年龄按结束时间、最近事件时间、创建时间里先到者算
// （system-design 1.4“已结束或长期不活跃的会话”）。running/waiting 的
// 会话不删——还在用的行不是清理对象。
//
// agent_messages 没有外键，孤儿不会随会话级联删除（票 06 清理联调）：
// 同一事务内先删这些会话的消息，再删会话行。删除条件用子查询表达，
// SQLite 与 PostgreSQL 都成立；返回值仍是受影响会话行数（原语义）。
func (s *Store) DeleteEndedSessionsBefore(ctx context.Context, before time.Time) (int64, error) {
	var deleted int64
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		expired := func(tx *gorm.DB) *gorm.DB {
			return tx.Model(&model.ClaudeSession{}).
				Select("id").
				Where("state IN ?", []string{model.ClaudeSessionStateEnded, model.ClaudeSessionStateIdle}).
				Where("COALESCE(ended_at, last_event_at, created_at) < ?", before)
		}
		if err := tx.Where("claude_session_id IN (?)", expired(tx)).
			Delete(&model.AgentMessage{}).Error; err != nil {
			return fmt.Errorf("failed to delete messages of expired sessions: %w", err)
		}
		q := tx.
			Where("state IN ?", []string{model.ClaudeSessionStateEnded, model.ClaudeSessionStateIdle}).
			Where("COALESCE(ended_at, last_event_at, created_at) < ?", before).
			Delete(&model.ClaudeSession{})
		if q.Error != nil {
			return fmt.Errorf("failed to delete ended sessions: %w", q.Error)
		}
		deleted = q.RowsAffected
		return nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

// DeleteAuditBefore 删除保留期已过的审计记录。
func (s *Store) DeleteAuditBefore(ctx context.Context, before time.Time) (int64, error) {
	q := s.db.Where("created_at < ?", before).Delete(&model.AuditEntry{})
	if err := q.Error; err != nil {
		return 0, fmt.Errorf("failed to delete expired audit entries: %w", err)
	}
	return q.RowsAffected, nil
}

// DeleteFinishedNotificationsBefore 删除保留期已过的终态通知出站行
// （system-design 1.4“notification_outbox 过期即删”）。只清终态行
// （sent/failed/cancelled）：pending 的行还没有送出，不属于“过期”。
func (s *Store) DeleteFinishedNotificationsBefore(ctx context.Context, before time.Time) (int64, error) {
	q := s.db.
		Where("status IN ? AND created_at < ?",
			[]string{model.OutboxStatusSent, model.OutboxStatusFailed, model.OutboxStatusCancelled}, before).
		Delete(&model.NotificationOutbox{})
	if err := q.Error; err != nil {
		return 0, fmt.Errorf("failed to delete finished notifications: %w", err)
	}
	return q.RowsAffected, nil
}
