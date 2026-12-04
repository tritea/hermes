// reencrypt：把全部记录级加密的密文批量重加密到当前激活密钥
// （system-design 第 4 节：轮换密钥就是增加新密钥并激活，旧数据由维护
// 命令批量处理）。按 id 游标分块推进，只重写编号不等于激活编号的行，
// 跑一半失败重跑也安全。
package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"git.podcode.net/podcode/hermes/internal/app"
	"git.podcode.net/podcode/hermes/pkg/config"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	"git.podcode.net/podcode/hermes/repository/codec"
	"git.podcode.net/podcode/hermes/repository/reencrypt"
)

// defaultReencryptChunk 是每批扫描的行数：维护命令跑在低峰，批量不必大。
const defaultReencryptChunk = 500

func newReencryptCmd() *cobra.Command {
	var chunk int
	re := &cobra.Command{
		Use:   "reencrypt",
		Short: "把全部加密列批量重加密到当前激活密钥",
		RunE: func(c *cobra.Command, _ []string) error {
			cfg, err := loadConfig(c)
			if err != nil {
				return err
			}
			stats, err := ReencryptAll(c.Context(), cfg, chunk)
			if err != nil {
				return err
			}
			logger, err := app.NewLogger(cfg.Log.Level, cfg.Log.Format)
			if err != nil {
				return err
			}
			logger.Info("重加密完成",
				"scanned", stats.Scanned, "reencrypted", stats.Reencrypted, "per_column", fmt.Sprint(stats.PerColumn))
			return nil
		},
	}
	re.Flags().IntVar(&chunk, "chunk", defaultReencryptChunk, "每批扫描的行数")
	return re
}

// ReencryptAll 打开数据库、确认迁移最新，然后把全部加密列重加密到配置的
// 激活密钥。cobra 入口与测试共用这一条路径（与 AddAdminUser 同款测试缝）。
func ReencryptAll(ctx context.Context, cfg *config.Config, chunk int) (*reencrypt.Stats, error) {
	keyring, err := crypto.NewKeyring(cfg.Crypto.MasterKeys, cfg.Crypto.ActiveKey)
	if err != nil {
		return nil, fmt.Errorf("failed to build keyring: %w", err)
	}
	db, err := database.Open(cfg.Database.Driver, cfg.Database.DSN)
	if err != nil {
		return nil, err
	}
	defer func() { _ = closeGorm(db) }()
	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	provider, err := migrate.NewProvider(cfg.Database.Driver, sqlDB)
	if err != nil {
		return nil, err
	}
	if err := migrate.EnsureUpToDate(ctx, provider); err != nil {
		return nil, err
	}
	return reencrypt.NewStore(db).Run(ctx, codec.New(keyring), chunk)
}
