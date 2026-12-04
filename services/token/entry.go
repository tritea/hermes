package token

import (
	"context"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
)

// newID 生成 UUIDv7；熵不足时退回 v4。
func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}

// newAuditEntry 拼一条审计记录，时间取业务时钟，客户地址从 context 取
// （pkg/contextx）。目标类型是 api_token，目标 ID 是 Token 本身；操作者是属主。
func (s *Service) newAuditEntry(ctx context.Context, userID, action, tokenID string, meta map[string]any) model.AuditEntry {
	return model.AuditEntry{
		ID:         newID(),
		UserID:     userID,
		IP:         contextx.IP(ctx),
		Action:     action,
		TargetType: model.AuditTargetAPIToken,
		TargetID:   tokenID,
		Meta:       meta,
		CreatedAt:  s.clock.Now(),
	}
}

// nowAt 返回当前业务时间（UTC）。
func (s *Service) nowAt() time.Time {
	return s.clock.Now()
}
