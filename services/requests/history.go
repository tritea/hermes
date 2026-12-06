// history.go：请求历史的读路径服务（P2-01，api.md 第 7 节）。筛选、
// 分页与属主隔离都由仓储的 user_id 条件保证；服务层做参数兜底、
// 时间范围校验与聚合计算。
package requests

import (
	"context"
	"fmt"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// 统计的默认时间范围（api.md 第 7 节 stats：缺省近 7 天）。
const StatsDefaultDays = 7

// ListRequestHistory 分页取属主的请求历史：筛选参数按 model.RequestFilter
// 的封闭词汇；分页沿用 page/limit（缺省在服务层兜底）。
func (s *Service) ListRequestHistory(ctx context.Context, userID string, f model.RequestFilter, page, limit int) ([]model.RequestHistoryRow, int64, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = requestsDefaultLimit
	}
	return s.store.ListRequestHistory(ctx, userID, f, page, limit)
}

// RequestHistoryRows 取属主的匹配行（导出 CSV 的行源），limit 为防失控
// 护栏（<=0 不限，传输层会给护栏值）。
func (s *Service) RequestHistoryRows(ctx context.Context, userID string, f model.RequestFilter, limit int) ([]model.RequestHistoryRow, error) {
	return s.store.ListHistoryRows(ctx, userID, f, limit)
}

// RequestStats 统计属主时间范围内的请求：总数、决策构成、平均/中位等待、
// 超时率、本地先处理率、按接入/项目/工具的分布与高风险占比；轮次按
// 时间范围内的 Stop 入口事件计数（近似口径，见 model.RequestStats 注释）。
// from 在 to 之后按 400 validation_failed 拒绝。
func (s *Service) RequestStats(ctx context.Context, userID string, from, to time.Time) (*model.RequestStats, error) {
	if !from.Before(to) {
		return nil, services.NewError(400, model.CodeValidationFailed,
			"时间范围不合法：from 必须早于 to")
	}
	rows, err := s.store.ListHistoryRows(ctx, userID, model.RequestFilter{
		Status: model.RequestHistoryStatusAll,
		From:   &from,
		To:     &to,
	}, 0)
	if err != nil {
		return nil, fmt.Errorf("failed to list stats rows: %w", err)
	}
	turns, err := s.countTurns(ctx, userID, from, to)
	if err != nil {
		return nil, err
	}
	stats := ComputeRequestStats(rows, from, to, turns)
	return &stats, nil
}

// countTurns 取轮次的近似计数：时间范围内的 Stop 入口事件数。计数器
// 缺席（装配层没接）时按 0 处理，统计页如实标注近似口径。
func (s *Service) countTurns(ctx context.Context, userID string, from, to time.Time) (int64, error) {
	if s.turns == nil {
		return 0, nil
	}
	n, err := s.turns.CountByUserAndEvent(ctx, userID, model.HookEventStop, from, to)
	if err != nil {
		return 0, fmt.Errorf("failed to count turn events: %w", err)
	}
	return n, nil
}
