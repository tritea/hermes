// 版本 7：会话补 title（票 P2-02）。UserPromptSubmit 载荷里的 session_title
// 只在用户自定义了会话标题时出现；已有会话行为空（界面回退项目名）。
// 文件名前缀就是版本号；只向前迁移（ADR-0003）。
package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00007, nil) // down 为 nil：只向前
}

func up00007(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx, &s7ClaudeSession{})
}
