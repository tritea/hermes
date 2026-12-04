package account

import (
	"context"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
)

// newAuditEntry 拼一条审计记录：操作者、动作、目标与 IP。客户地址从
// context 取（pkg/contextx），不作为显式参数层层传递。时间取业务时钟，
// ID 由调用方传入的 entry.ID 已生成好的 UUID。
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

// newID 生成 UUIDv7 字符串；熵不足时退回 v4，不因此拒绝业务。
func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}

// nowAt 返回当前业务时间（UTC）。
func (s *Service) nowAt() time.Time {
	return s.clock.Now()
}
