// Package pendingrequest 是请求存在性的只读查询（票 P2-02）：提醒分支在
// 建 permission_prompt_seen 提醒前要先确认该会话没有 pending 的请求（有就
// 去重）。请求域的写入与状态机在 repository/request，这里只提供这一个
// 只读存在性查询，两边互不依赖。
package pendingrequest

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// Store 是请求存在性的只读查询实现。db 是默认连接；事务经由 context
// 传播（pkg/dbtx），本包不自己开启事务。
type Store struct {
	db *gorm.DB
}

// NewStore 返回仓储实现。db 由装配层传入。
func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

// HasPendingBySession 报告属主的一个会话是否还有 pending 的请求（票
// P2-02 的提醒去重）。pending 是请求唯一会被提醒覆盖的进行时状态。
func (s *Store) HasPendingBySession(ctx context.Context, userID, sessionID string) (bool, error) {
	var count int64
	err := dbtx.From(ctx, s.db).Model(&model.Request{}).
		Where("user_id = ? AND claude_session_id = ? AND status = ?",
			userID, sessionID, model.RequestStatusPending).
		Limit(1).
		Count(&count).Error
	if err != nil {
		return false, fmt.Errorf("failed to count pending requests by session: %w", err)
	}
	return count > 0, nil
}
