// 版本 12：用户设置补一轮结束提醒的在场阈值列（票 14）：turn_notice_idle_
// minutes（int，默认 10，0 = 每轮都提醒，上界 1440）。判定在 agentserver
// 的 notifyTurnFinished：轮结束距该会话最后一条 user 消息超过阈值才创建
// 收件箱提醒（用户可能已离开）。已有设置行走列默认值 10。文件名前缀就是
// 版本号；只向前迁移（ADR-0003）。
package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00012, nil) // down 为 nil：只向前
}

func up00012(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx, &s12UserSetting{})
}
