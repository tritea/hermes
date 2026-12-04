package migrate

import (
	"context"
	"fmt"

	"github.com/pressly/goose/v3"
)

// PendingError 表示数据库有未执行的迁移。它的错误信息指明迁移命令，
// serve 以此拒绝启动（system-design 3.8 第 2 步）。
type PendingError struct {
	Version int64 // 数据库当前已应用的版本
}

// Error 实现 error。信息里给出要执行的迁移命令。
func (e *PendingError) Error() string {
	return fmt.Sprintf("存在未执行的数据库迁移（当前版本 %d），请先执行: hermes migrate", e.Version)
}

// EnsureUpToDate 在有未执行的迁移时返回 *PendingError，否则返回 nil。
// serve 启动与 readyz 都用它。
func EnsureUpToDate(ctx context.Context, provider *goose.Provider) error {
	pending, err := HasPending(ctx, provider)
	if err != nil {
		return err
	}
	if !pending {
		return nil
	}
	version, err := Version(ctx, provider)
	if err != nil {
		return err
	}
	return &PendingError{Version: version}
}
