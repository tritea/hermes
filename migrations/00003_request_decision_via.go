// 版本 3：requests 补 decision_via 列（api.md 第 7 节：请求结束后 decision
// 给出“它是从网页还是 API 提交的”；版本 1 的快照没有承载它的字段）。
// 文件名前缀就是版本号；只向前迁移（ADR-0003）。
package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00003, nil) // down 为 nil：只向前
}

func up00003(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx, &s3Request{})
}
