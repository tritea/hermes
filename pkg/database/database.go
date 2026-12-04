// Package database 负责按配置打开 SQLite 或 PostgreSQL。
// 两种驱动都启用 TranslateError：唯一键冲突等错误翻译成统一的
// gorm.ErrDuplicatedKey，业务层不必区分方言。
package database

import (
	"fmt"

	"gorm.io/gorm"
)

// 与 pkg/config 里的取值保持一致。
const (
	DriverSQLite   = "sqlite"
	DriverPostgres = "postgres"
)

// Open 按驱动名分发。driver 只接受 sqlite 与 postgres。
func Open(driver, dsn string) (*gorm.DB, error) {
	switch driver {
	case DriverSQLite:
		return OpenSQLite(dsn)
	case DriverPostgres:
		return OpenPostgres(dsn)
	default:
		return nil, fmt.Errorf("database.driver 取值 %q 不合法，必须是 sqlite 或 postgres", driver)
	}
}
