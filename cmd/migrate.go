// migrate：执行全部未应用的迁移。
package cmd

import (
	"github.com/spf13/cobra"

	"git.podcode.net/podcode/hermes/internal/app"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
)

func newMigrateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "migrate",
		Short: "执行数据库迁移到最新版本",
		RunE:  runMigrate,
	}
}

func runMigrate(cmd *cobra.Command, _ []string) error {
	cfg, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	logger, err := app.NewLogger(cfg.Log.Level, cfg.Log.Format)
	if err != nil {
		return err
	}

	db, err := database.Open(cfg.Database.Driver, cfg.Database.DSN)
	if err != nil {
		return err
	}
	defer func() { _ = closeGorm(db) }()
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}

	provider, err := migrate.NewProvider(cfg.Database.Driver, sqlDB)
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	results, err := migrate.Up(ctx, provider)
	if err != nil {
		return err
	}
	version, err := migrate.Version(ctx, provider)
	if err != nil {
		return err
	}
	logger.Info("迁移完成", "applied", len(results), "version", version)
	return nil
}
