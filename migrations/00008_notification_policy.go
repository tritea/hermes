// 版本 8：用户设置补通知策略五列（票 P2-03）：静默时段起止（HH:MM，
// 空=关闭）、静默时区（IANA，默认 Asia/Shanghai）、静音来源（API Token
// ID 的 JSON 文本数组）与临近超时提醒开关（默认开）。已有设置行走列默认值：
// 静默关闭、时区 Asia/Shanghai、没有静音来源、临近超时提醒开启。
// 文件名前缀就是版本号；只向前迁移（ADR-0003）。
package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00008, nil) // down 为 nil：只向前
}

func up00008(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx, &s8UserSetting{})
}
