// Package pendingrequest 是请求存在性的只读查询（票 P2-02）：提醒分支在
// 建 permission_prompt_seen 提醒前要先确认该会话没有 pending 的请求（有就
// 去重）。请求域的写入与状态机在 repository/request，这里只提供只读的
// 存在性与计数查询，两边互不依赖。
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

// CountPendingBySessions 一条 GROUP BY 查询数出属主各会话仍处 pending 的
// 请求行数（票 06，spec 4.4）：列表页的 pending_requests 与读视图状态校正
// 的依据。一条 IN + GROUP BY，不逐会话 N+1。只数 status=pending 的行——
// 已决策或过期的终态行不算、别人的请求不串数（user_id 条件，ADR-0006）；值守
// 等待中的提醒不在 requests 表里，天然不计。查不到的会话 ID 不在返回的
// map 里，调用方按 0 处理。ids 为空直接返回空 map，不发查询。
func (s *Store) CountPendingBySessions(ctx context.Context, userID string, sessionIDs []string) (map[string]int64, error) {
	counts := make(map[string]int64, len(sessionIDs))
	if len(sessionIDs) == 0 {
		return counts, nil
	}
	var rows []struct {
		ClaudeSessionID string
		N               int64
	}
	err := dbtx.From(ctx, s.db).Model(&model.Request{}).
		Select("claude_session_id, COUNT(*) AS n").
		Where("user_id = ? AND claude_session_id IN ? AND status = ?",
			userID, sessionIDs, model.RequestStatusPending).
		Group("claude_session_id").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to count pending requests by sessions: %w", err)
	}
	for i := range rows {
		counts[rows[i].ClaudeSessionID] = rows[i].N
	}
	return counts, nil
}
