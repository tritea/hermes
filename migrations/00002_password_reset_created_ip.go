// 版本 2：password_resets 补 created_ip 列（system-design 1.1 的字段清单，
// 版本 1 的快照漏了它）。文件名前缀就是版本号；只向前迁移（ADR-0003）。
package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00002, nil) // down 为 nil：只向前
}

func up00002(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx, &s2PasswordReset{})
}
