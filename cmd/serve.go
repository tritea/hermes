// serve：启动 HTTP 服务。
package cmd

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/internal/app"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/config"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
)

// shutdownTimeout 是优雅退出的收尾时间：给挂起的 hook 调用机会回空回应。
// 挂起调用的登记与排空随 hook 接收工单接入；本工单先落服务器框架。
const shutdownTimeout = 5 * time.Second

func newServeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "启动 HTTP 服务",
		RunE:  runServe,
	}
}

func runServe(cmd *cobra.Command, _ []string) error {
	cfg, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	logger, err := app.NewLogger(cfg.Log.Level, cfg.Log.Format)
	if err != nil {
		return err
	}
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 有未执行的迁移就拒绝启动，错误信息给出迁移命令（system-design 3.8）。
	db, err := openAndCheckMigrations(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = closeGorm(db) }()

	application, err := app.Build(cfg, db, app.Deps{Clock: clock.NewSystem(), Log: logger})
	if err != nil {
		return err
	}
	return serveHTTP(ctx, cfg.Server.Host, cfg.Server.Port, application.Router(), logger)
}

// openAndCheckMigrations 打开数据库并确认迁移是最新。
func openAndCheckMigrations(ctx context.Context, cfg *config.Config) (*gorm.DB, error) {
	db, err := database.Open(cfg.Database.Driver, cfg.Database.DSN)
	if err != nil {
		return nil, err
	}
	sqlDB, err := db.DB()
	if err != nil {
		_ = closeGorm(db)
		return nil, err
	}
	provider, err := migrate.NewProvider(cfg.Database.Driver, sqlDB)
	if err != nil {
		_ = closeGorm(db)
		return nil, err
	}
	if err := migrate.EnsureUpToDate(ctx, provider); err != nil {
		_ = closeGorm(db)
		return nil, err
	}
	return db, nil
}

// serveHTTP 监听并在 ctx 结束后优雅退出：
// 停止接收新请求，给挂起的调用收尾时间，然后关闭连接池。
// 信号处理在 runServe 里：注入 ctx 让测试不用真的发信号。
func serveHTTP(ctx context.Context, host string, port int, handler http.Handler, logger *slog.Logger) error {
	srv := &http.Server{
		Addr:              net.JoinHostPort(host, strconv.Itoa(port)),
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// 不设 Read/WriteTimeout：hook 最长挂 9 分钟
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	logger.Info("hermes 已启动", "addr", srv.Addr)

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Warn("http 关闭超时，剩余请求被放弃", "err", err)
	}
	logger.Info("hermes 已退出")
	return nil
}
