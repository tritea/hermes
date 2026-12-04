// Package audit 负责追加审计记录。动作词汇是封闭集合（model 的
// Audit* 常量）；记录一旦写入不再修改。
package audit

import (
	"context"
	"fmt"
	"maps"

	"git.podcode.net/podcode/hermes/model"
)

// Store 是审计记录的存储能力，由 repository/audit 实现。
type Store interface {
	Create(ctx context.Context, entry *model.AuditEntry) error
}

// Recorder 是使用方（services/account、services/auth）注入的审计能力，
// 实现 Record 即满足它们各自定义的 AuditRecorder 接口。
type Recorder struct {
	store Store
}

// NewRecorder 返回审计记录器。
func NewRecorder(store Store) *Recorder {
	return &Recorder{store: store}
}

// Record 追加一条审计记录。meta 拷贝后再存，避免调用方事后改动共享的 map。
// ID 与 CreatedAt 由调用方填好：审计时间一律取业务时钟。
func (r *Recorder) Record(ctx context.Context, entry model.AuditEntry) error {
	if entry.Meta != nil {
		entry.Meta = maps.Clone(entry.Meta)
	}
	if err := r.store.Create(ctx, &entry); err != nil {
		return fmt.Errorf("failed to record audit %s: %w", entry.Action, err)
	}
	return nil
}
