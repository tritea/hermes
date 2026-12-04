package database

import (
	"fmt"
	"log/slog"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// open 是两个驱动共用的打开逻辑：
// 小连接池（单副本够用）、UTC 时间、警告级别以上的 SQL 日志，
// ParameterizedQueries 保证参数值永不输出。
func open(d gorm.Dialector, maxOpen int) (*gorm.DB, error) {
	dbLogger := logger.NewSlogLogger(slog.Default(), logger.Config{
		SlowThreshold:             200 * time.Millisecond,
		ParameterizedQueries:      true, // 只打占位符，不输出参数值
		IgnoreRecordNotFoundError: true,
		LogLevel:                  logger.Warn,
	})
	db, err := gorm.Open(d, &gorm.Config{
		TranslateError: true,
		Logger:         dbLogger,
		NowFunc:        func() time.Time { return time.Now().UTC() },
	})
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("failed to get sql.DB: %w", err)
	}
	sqlDB.SetMaxOpenConns(maxOpen)
	sqlDB.SetMaxIdleConns(maxOpen)
	sqlDB.SetConnMaxLifetime(time.Hour)
	return db, nil
}
