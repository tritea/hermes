// audit.go：审计条目的元数据视图（api.md 第 11 节、ADR-0005）：管理员
// 只看动作、目标、IP 与时间，meta 列在服务层裁掉。
package admin

import (
	"context"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
)

// AuditItem 是管理员看到的审计条目：只有元数据，不含 meta。
type AuditItem struct {
	Action     string    `json:"action"`
	TargetType string    `json:"target_type"`
	TargetID   string    `json:"target_id"`
	IP         string    `json:"ip"`
	CreatedAt  time.Time `json:"created_at"`
}

// ListAuditInput 是审计列表的查询参数。
type ListAuditInput struct {
	Action string
	Page   int
	Limit  int
}

// ListAudit 分页返回审计的元数据条目（api.md 第 11 节 GET /admin/audit）：
// meta 列在这里被裁掉——含 meta 的任何形态都不离开本层。
func (s *Service) ListAudit(ctx context.Context, in ListAuditInput) ([]AuditItem, int64, error) {
	if in.Page < 1 {
		in.Page = listDefaultPage
	}
	if in.Limit < 1 || in.Limit > listMaxLimit {
		in.Limit = listDefaultLimit
	}
	rows, total, err := s.audits.List(ctx, in.Action, in.Page, in.Limit)
	if err != nil {
		return nil, 0, err
	}
	items := make([]AuditItem, 0, len(rows))
	for i := range rows {
		items = append(items, AuditItem{
			Action:     rows[i].Action,
			TargetType: rows[i].TargetType,
			TargetID:   rows[i].TargetID,
			IP:         rows[i].IP,
			CreatedAt:  rows[i].CreatedAt,
		})
	}
	return items, total, nil
}

// newAuditEntry 拼一条审计记录：操作者是管理员（命令行为空），
// 客户地址与浏览器标识从 context 取（pkg/contextx），时间取业务时钟。
func (s *Service) newAuditEntry(ctx context.Context, operatorID, action, targetType, targetID string, meta map[string]any) model.AuditEntry {
	return model.AuditEntry{
		ID:         newAuditID(),
		UserID:     operatorID,
		IP:         contextx.IP(ctx),
		Action:     action,
		TargetType: targetType,
		TargetID:   targetID,
		Meta:       meta,
		CreatedAt:  s.clock.Now(),
	}
}

// newAuditID 生成 UUIDv7；熵不足时退回 v4，不为这个拒绝一次审计写入。
func newAuditID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}
