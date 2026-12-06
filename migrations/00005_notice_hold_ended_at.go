// 版本 5：提醒补 hold_ended_at（ADR-0007、票 02）。值守挂起到点时把提醒
// 标为“等待已结束”；已有提醒行为空。文件名前缀就是版本号；只向前迁移
// （ADR-0003）。
package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00005, nil) // down 为 nil：只向前
}

func up00005(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx, &s5Notice{})
}
