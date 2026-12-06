// stats.go：统计聚合的纯函数（P2-01）。输入是仓储投影行（元数据 + 会话
// 项目与 Token 摘要，无加密列），输出 model.RequestStats。聚合在应用层
// 做而不是数据库方言函数：SQLite 与 PostgreSQL 的结果形状完全一致，也
// 让超时/本地先处理这类组合口径只写一遍。
package requests

import (
	"sort"
	"time"

	"git.podcode.net/podcode/hermes/model"
)

// ComputeRequestStats 从历史投影行聚合统计。from/to 只是回显给客户端的
// 应用范围；全部计数只来自行本身。turnCount 是轮次的近似计数（Stop
// 入口事件数），直接透传并带上近似标注。
func ComputeRequestStats(rows []model.RequestHistoryRow, from, to time.Time, turnCount int64) model.RequestStats {
	stats := model.RequestStats{
		From:            from,
		To:              to,
		ByStatus:        map[string]int64{},
		ByDecisionType:  map[string]int64{},
		ByDecisionVia:   map[string]int64{},
		TurnCount:       turnCount,
		TurnCountApprox: true,
	}
	waits := make([]float64, 0, len(rows))
	for i := range rows {
		row := rows[i]
		stats.Total++
		stats.ByStatus[row.Status]++
		if row.DecisionType != "" {
			stats.ByDecisionType[row.DecisionType]++
		}
		if row.DecisionVia != "" {
			stats.ByDecisionVia[row.DecisionVia]++
		}
		switch row.Status {
		case model.RequestStatusPending:
			stats.Pending++
		case model.RequestStatusExpired, model.RequestStatusDeniedTimeout:
			stats.TimeoutCount++
		case model.RequestStatusClientGone:
			stats.LocalHandledCount++
		}
		if len(row.RiskFlags) > 0 {
			stats.RiskCount++
		}
		if d := waitSecondsOf(row); d >= 0 {
			waits = append(waits, d)
		}
		tokenKey, projectKey := bucketKeyOf(row)
		stats.ByToken = appendBucket(stats.ByToken, tokenKey)
		stats.ByProject = appendBucket(stats.ByProject, projectKey)
		stats.ByTool = appendBucket(stats.ByTool, row.ToolName)
	}
	stats.Decided = int64(len(waits))
	stats.WaitSamples = stats.Decided
	stats.AvgWaitSeconds = meanOf(waits)
	stats.MedianWaitSeconds = medianOf(waits)
	stats.TimeoutRate = rateOf(stats.TimeoutCount, stats.Total)
	stats.LocalHandledRate = rateOf(stats.LocalHandledCount, stats.Total)
	stats.RiskRate = rateOf(stats.RiskCount, stats.Total)
	stats.ByToken = sortBuckets(stats.ByToken)
	stats.ByProject = sortBuckets(stats.ByProject)
	stats.ByTool = sortBuckets(stats.ByTool)
	return stats
}

// waitSecondsOf 计算等待时长（created → decided_at，秒）。未决策返回
// -1（不进样本）；decided_at 早于 created_at（脏数据）也返回 -1。
func waitSecondsOf(row model.RequestHistoryRow) float64 {
	if row.DecidedAt == nil {
		return -1
	}
	d := row.DecidedAt.Sub(row.CreatedAt).Seconds()
	if d < 0 {
		return -1
	}
	return d
}

// bucketKeyOf 收敛分布键：Token 优先用名称（用户可读），没有名称时用
// ID；两者都空（会话行已被保留期清理）归入空键桶。项目名同理。
func bucketKeyOf(row model.RequestHistoryRow) (token, project string) {
	token = row.TokenName
	if token == "" {
		token = row.TokenID
	}
	project = row.ProjectName
	return token, project
}

// appendBucket 累加一个分桶：已有同键桶则计数加一，否则追加新桶。
func appendBucket(buckets []model.RequestStatBucket, key string) []model.RequestStatBucket {
	for i := range buckets {
		if buckets[i].Key == key {
			buckets[i].Count++
			return buckets
		}
	}
	return append(buckets, model.RequestStatBucket{Key: key, Count: 1})
}

// sortBuckets 把分布按计数降序、同计数按键名升序排：展示稳定。
func sortBuckets(buckets []model.RequestStatBucket) []model.RequestStatBucket {
	sort.SliceStable(buckets, func(i, j int) bool {
		if buckets[i].Count != buckets[j].Count {
			return buckets[i].Count > buckets[j].Count
		}
		return buckets[i].Key < buckets[j].Key
	})
	return buckets
}

// meanOf 求均值；空样本返回 0。
func meanOf(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	return sum / float64(len(values))
}

// medianOf 求中位数：偶数样本取中间两数的均值。空样本返回 0。输入
// 切片会被排序（调用方传入的是自己拥有的切片，排序无副作用问题）。
func medianOf(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sort.Float64s(values)
	mid := len(values) / 2
	if len(values)%2 == 1 {
		return values[mid]
	}
	return (values[mid-1] + values[mid]) / 2
}

// rateOf 计算占比：分母为 0 时返回 0。
func rateOf(part, total int64) float64 {
	if total == 0 {
		return 0
	}
	return float64(part) / float64(total)
}
