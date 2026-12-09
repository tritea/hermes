package token

import (
	"context"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
)

// List 列出属主的全部 Token（api.md 第 6 节）：永远没有明文与散列，
// 只有 id、名称、public_id 与时间；已吊销的也在列表里，带 revoked_at。
func (s *Service) List(ctx context.Context, userID string) ([]model.APITokenSummary, error) {
	rows, err := s.tokens.ListAPITokensByUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to list api tokens: %w", err)
	}
	out := make([]model.APITokenSummary, 0, len(rows))
	for _, row := range rows {
		policy := row.Policy()
		out = append(out, model.APITokenSummary{
			ID:              row.ID,
			Name:            row.Name,
			PublicID:        row.PublicID,
			Purpose:         row.Purpose,
			WatchMode:       policy.WatchMode,
			EventPolicy:     policy.EventPolicy,
			StopHoldSeconds: policy.StopHoldSeconds,
			CreatedAt:       row.CreatedAt,
			LastUsedAt:      row.LastUsedAt,
			RevokedAt:       row.RevokedAt,
		})
	}
	return out, nil
}
