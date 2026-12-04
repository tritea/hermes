// stats.go：汇总统计（api.md 第 11 节 GET /admin/stats）。
package admin

import (
	"context"

	"git.podcode.net/podcode/hermes/model"
)

// GetStats 返回汇总统计：用户数、请求数、当前挂起数。
func (s *Service) GetStats(ctx context.Context) (model.AdminStats, error) {
	return s.admins.GetStats(ctx)
}
