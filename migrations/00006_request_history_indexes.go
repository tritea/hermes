// 版本 6：requests 补历史查询的复合索引（P2-01）。查询形状：属主 + 状态
// + 时间（历史列表）、属主 + 会话 + 时间（按会话回看）、属主 + 接入
// （按接入筛选，经会话行关联）。已有行不动，只建索引；只向前迁移
// （ADR-0003）。
package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00006, nil) // down 为 nil：只向前
}

func up00006(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx, &s6Request{}, &s6ClaudeSession{})
}
