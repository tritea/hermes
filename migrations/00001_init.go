// 版本 1：建立全部 v1 表（system-design 1.1–1.3）。文件名前缀就是版本号。
package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00001, nil) // down 为 nil：只向前
}

func up00001(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx,
		// 1.1 用户、登录与凭证
		&s1User{}, &s1EmailCode{}, &s1PasswordReset{}, &s1LoginSession{}, &s1APIToken{},
		// 1.2 会话与事件
		&s1ClaudeSession{}, &s1Request{}, &s1Notice{}, &s1Instruction{},
		&s1HookEvent{}, &s1UserEvent{},
		// 1.3 通知、审计与设置
		&s1NotificationOutbox{}, &s1PushSubscription{}, &s1UserSetting{},
		&s1AuditLog{}, &s1SystemSetting{},
	)
}
