// Package userfeed 是用户事件流（user_events）的数据访问（GORM，
// system-design 1.2 与第 4 节事件序号）。主键是 (user_id, seq)，没有 id 列。
// 序号在写入的同一事务里分配（MAX(seq)+1），并发撞键就地重试——
// SQLite 单写者天然串行；PostgreSQL READ COMMITTED 下语句级失败
// 不影响事务继续，重读 MAX 即可拿到已提交的新序号。
// 仓储只提供带属主条件的方法（ADR-0006）；接口定义在
// services/userfeed 包里，本包提供实现。
package userfeed

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// maxAppendAttempts 是序号撞键后的重试上限：并发写入同一用户时
// MAX+1 可能撞主键，重读后重试；连续超过上限视为数据库异常。
const maxAppendAttempts = 5

// Store 是用户事件流的仓储实现。db 是默认连接；事务经由 context 传播
// （pkg/dbtx），本包不自己开启事务。
type Store struct {
	db *gorm.DB
}

// NewStore 返回仓储实现。db 由装配层传入。
func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

// AppendUserEvent 插入一条事件：在同一事务里先分配序号（该用户当前
// MAX(seq)+1）再写入，写入成功后把 Seq 回填进 ev。并发撞键时就地重试。
func (s *Store) AppendUserEvent(ctx context.Context, ev *model.UserEvent) error {
	var lastErr error
	for attempt := 0; attempt < maxAppendAttempts; attempt++ {
		if err := s.appendOnce(ctx, ev); err != nil {
			if !errors.Is(err, gorm.ErrDuplicatedKey) {
				return err
			}
			lastErr = err
			continue
		}
		return nil
	}
	return fmt.Errorf("failed to append user event after %d attempts: %w", maxAppendAttempts, lastErr)
}

// appendOnce 做一次分配加写入。撞唯一键返回 gorm.ErrDuplicatedKey 的
// 包装错误，由 AppendUserEvent 重试。
func (s *Store) appendOnce(ctx context.Context, ev *model.UserEvent) error {
	seq, err := s.nextSeq(ctx, ev.UserID)
	if err != nil {
		return err
	}
	ev.Seq = seq
	if err := dbtx.From(ctx, s.db).Create(ev).Error; err != nil {
		return fmt.Errorf("failed to create user event: %w", err)
	}
	return nil
}

// nextSeq 取该用户的下一个序号：当前 MAX(seq)+1，没有事件从 1 开始。
// 分配与写入在同一事务里执行（事务经 context 传播），保证按用户严格递增。
func (s *Store) nextSeq(ctx context.Context, userID string) (int64, error) {
	var maxSeq *int64
	err := dbtx.From(ctx, s.db).
		Model(&model.UserEvent{}).
		Select("MAX(seq)").
		Where("user_id = ?", userID).
		Scan(&maxSeq).Error
	if err != nil {
		return 0, fmt.Errorf("failed to read max user event seq: %w", err)
	}
	if maxSeq == nil {
		return 1, nil
	}
	return *maxSeq + 1, nil
}

// ListUserEventsSince 取属主大于 cursor 的事件，按 seq 升序，最多 limit 条。
func (s *Store) ListUserEventsSince(ctx context.Context, userID string, cursor int64, limit int) ([]model.UserEvent, error) {
	if limit <= 0 {
		return []model.UserEvent{}, nil
	}
	var rows []model.UserEvent
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND seq > ?", userID, cursor).
		Order("seq ASC").
		Limit(limit).
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list user events since %d: %w", cursor, err)
	}
	return rows, nil
}
