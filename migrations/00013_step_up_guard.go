// 版本 13：高危操作邮箱二次验证（票 26）——三个表的列扩展：
//   - email_codes 补 purpose（默认 verify_email）与 login_session_id：
//     注册验证码与 step_up 验证码共用一张表但按 purpose 隔离，互相不会
//     顶掉或误消费；后续票 25 可复用 login_region 用途。
//   - login_sessions 补 step_up_verified_until：解锁态绑定当前登录；
//   - users 补 step_up_fail_count 与 step_up_locked_until：失败计数与
//     账号级锁定状态必须落库，重启服务不能逃逸。
//
// 文件名前缀就是版本号；只向前迁移（ADR-0003）。
package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00013, nil) // down 为 nil：只向前
}

func up00013(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx, &s13EmailCode{}, &s13LoginSession{}, &s13User{})
}
