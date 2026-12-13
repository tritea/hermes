// 版本 14：异地登录地区守卫（票 25，security-design §5 C1）——users 表补：
//   - trusted_region：该账号当前唯一可信地区的稳定比对键（国家|省份[|城市]，
//     空串表示还没有首次公网登录）；
//   - trusted_region_label：给人看的地名（中国·广东·深圳），只做展示；
//   - region_fail_count 与 region_locked_until：连续输错验证码的计数与
//     账号级锁定状态，必须落库，重启服务不能逃逸。
//
// 验证码复用票 26 落地的 email_codes.purpose（本票取值 login_region），
// 不新增列、不重复建表。文件名前缀就是版本号；只向前迁移（ADR-0003）。
package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00014, nil) // down 为 nil：只向前
}

func up00014(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx, &s14User{})
}
