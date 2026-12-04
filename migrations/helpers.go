// helpers.go 把 goose 事务包装成 GORM 会话，让每个迁移对
// “当时版本的模型快照”调用 AutoMigrate（ADR-0003）。
// 改列名、删列这类 AutoMigrate 做不到的变化，要用 tx.Exec 显式补。
package migrations

import (
	"context"
	"fmt"

	"github.com/glebarez/sqlite"
	"github.com/pressly/goose/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// activeDialect 记录本次迁移运行针对的方言。goose 不会把方言传给迁移函数，
// 由 pkg/migrate 在创建 provider 前设置；迁移执行是单协程的，包级变量安全。
var activeDialect string

// SetDialect 记录本次迁移针对的数据库方言。dialect 取 goose 的常量值：
// goose.DialectSQLite3（"sqlite3"）或 goose.DialectPostgres（"postgres"）。
func SetDialect(dialect goose.Dialect) error {
	switch dialect {
	case goose.DialectSQLite3, goose.DialectPostgres:
		activeDialect = string(dialect)
		return nil
	default:
		return fmt.Errorf("failed to set migration dialect: unsupported dialect %q", dialect)
	}
}

// automigrate 把 *sql.Tx（或 *sql.DB）包成 GORM 会话并对快照结构体执行
// AutoMigrate。会话直接复用 goose 的事务连接：迁移成功则随事务提交，
// 失败则随事务回滚， goose 的版本表与表结构保持一致。
func automigrate(ctx context.Context, conn gorm.ConnPool, models ...any) error {
	var d gorm.Dialector = sqlite.Dialector{Conn: conn}
	if activeDialect == string(goose.DialectPostgres) {
		d = postgres.Dialector{Config: &postgres.Config{Conn: conn}}
	}
	db, err := gorm.Open(d, &gorm.Config{Logger: logger.Discard})
	if err != nil {
		return fmt.Errorf("failed to open gorm session on migration tx: %w", err)
	}
	if err := db.WithContext(ctx).AutoMigrate(models...); err != nil {
		return fmt.Errorf("failed to automigrate snapshot models: %w", err)
	}
	return nil
}
