// 版本 4：API Token 补值守策略三列，用户设置补通知节流上限（ADR-0007、
// api.md 第 6、10 节）。已存在的 Token 默认守值关闭、全部事件接入、挂起
// 60 秒；已有设置行默认每渠道每小时 30 条。文件名前缀就是版本号；
// 只向前迁移（ADR-0003）。
package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00004, nil) // down 为 nil：只向前
}

func up00004(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx, &s4APIToken{}, &s4UserSetting{})
}
