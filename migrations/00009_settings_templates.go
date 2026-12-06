// 版本 9：用户设置补两组快捷文案模板（票 P2-04）：拒绝附言与指令模板，
// 都是 JSON 数组的密文（各最多 10 条、每条不超过 200 字）。已有设置行走
// 列默认值空（没有模板）。文件名前缀就是版本号；只向前迁移（ADR-0003）。
package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00009, nil) // down 为 nil：只向前
}

func up00009(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx, &s9UserSetting{})
}
