package auth

import (
	"context"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
)

// newAuditEntry 拼一条审计记录，时间取业务时钟。客户地址从 context 取
// （pkg/contextx），不作为显式参数层层传递。
func (s *Service) newAuditEntry(ctx context.Context, userID, action, targetID string, meta map[string]any) model.AuditEntry {
	return model.AuditEntry{
		ID:         newID(),
		UserID:     userID,
		IP:         contextx.IP(ctx),
		Action:     action,
		TargetType: model.AuditTargetUser,
		TargetID:   targetID,
		Meta:       meta,
		CreatedAt:  s.clock.Now(),
	}
}

// nowAt 返回当前业务时间（UTC）。
func (s *Service) nowAt() time.Time {
	return s.clock.Now()
}
