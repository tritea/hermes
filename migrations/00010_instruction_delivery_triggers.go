// 版本 10：指令补送达时机两列（ADR-0008）：一轮结束时续做（on_stop，
// 默认开）与下次本地提交提示词时附带（on_prompt，默认关）。已有排队
// 指令按默认时机处理：守在一轮结束时带走。文件名前缀就是版本号；
// 只向前迁移（ADR-0003）。
package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00010, nil) // down 为 nil：只向前
}

func up00010(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx, &s10Instruction{})
}
