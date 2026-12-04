// Package migrate 负责 goose 版本化迁移的执行与状态检查。
// 只向前，不提供回滚；迁移函数在 migrations 包里注册（ADR-0003）。
package migrate

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/pressly/goose/v3"

	"git.podcode.net/podcode/hermes/migrations" // 注册迁移函数并拿到方言设置入口
)

// DriverToDialect 把配置里的 database.driver 映射为 goose 方言。
func DriverToDialect(driver string) (goose.Dialect, error) {
	switch driver {
	case "sqlite":
		return goose.DialectSQLite3, nil
	case "postgres":
		return goose.DialectPostgres, nil
	default:
		return "", fmt.Errorf("database.driver 取值 %q 不合法，必须是 sqlite 或 postgres", driver)
	}
}

// NewProvider 创建迁移执行器。它会同时把方言告诉 migrations 包，
// 供迁移内的 AutoMigrate 选择 GORM dialector。
func NewProvider(driver string, sqlDB *sql.DB) (*goose.Provider, error) {
	dialect, err := DriverToDialect(driver)
	if err != nil {
		return nil, err
	}
	if err := migrations.SetDialect(dialect); err != nil {
		return nil, err
	}
	provider, err := goose.NewProvider(dialect, sqlDB, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create migration provider: %w", err)
	}
	return provider, nil
}

// Up 执行全部未应用的迁移，返回本次应用的条目。
func Up(ctx context.Context, provider *goose.Provider) ([]*goose.MigrationResult, error) {
	results, err := provider.Up(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to run migrations: %w", err)
	}
	return results, nil
}

// HasPending 报告是否还有未执行的迁移。
func HasPending(ctx context.Context, provider *goose.Provider) (bool, error) {
	pending, err := provider.HasPending(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to check pending migrations: %w", err)
	}
	return pending, nil
}

// Version 返回数据库当前的迁移版本。
func Version(ctx context.Context, provider *goose.Provider) (int64, error) {
	version, err := provider.GetDBVersion(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get migration version: %w", err)
	}
	return version, nil
}
