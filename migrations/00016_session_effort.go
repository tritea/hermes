// 版本 16：claude_sessions 补 effort 列（票 58）：远程对话的推理强度
// （--effort 的原样值 low|medium|high|max；空 = 不传）。复用已有的 model
// 列（--model 原样值；default/空 = 不传）。AutoMigrate 只加列不删列
// （ADR-0003）。文件名前缀就是版本号；只向前迁移。
package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00016, nil) // down 为 nil：只向前
}

func up00016(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx, &s16ClaudeSession{})
}
