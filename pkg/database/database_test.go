package database_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/pkg/database"
)

// closeDB 在测试结束时关闭连接池。注册为 Cleanup（LIFO），
// 会先于 t.TempDir 的清理执行，避免 Windows 上文件句柄未释放导致临时目录删除失败。
func closeDB(t *testing.T, db *gorm.DB) {
	if sqlDB, err := db.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
}

func openSQLite(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "hermes.db"))
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func pragma(t *testing.T, db *gorm.DB, name string) string {
	t.Helper()
	var got string
	require.NoError(t, db.Raw("PRAGMA "+name).Scan(&got).Error)
	return got
}

func TestOpenSQLite_AppliesPragmas(t *testing.T) {
	db := openSQLite(t)
	require.NoError(t, db.Exec("SELECT 1").Error) // 触发一次连接
	assert.Equal(t, "wal", pragma(t, db, "journal_mode"))
	assert.Equal(t, "1", pragma(t, db, "foreign_keys"))
	assert.Equal(t, "5000", pragma(t, db, "busy_timeout"))
	assert.Equal(t, "1", pragma(t, db, "secure_delete"))
}

func TestOpenSQLite_CreatesParentDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	db, err := database.OpenSQLite(filepath.Join(dir, "hermes.db"))
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	require.DirExists(t, dir)
}

func TestOpenSQLite_TranslatesDuplicateKey(t *testing.T) {
	db := openSQLite(t)
	require.NoError(t, db.Exec("CREATE TABLE tags (name TEXT UNIQUE NOT NULL)").Error)
	require.NoError(t, db.Exec("INSERT INTO tags (name) VALUES ('a')").Error)
	err := db.Exec("INSERT INTO tags (name) VALUES ('a')").Error
	require.Error(t, err)
	assert.True(t, errors.Is(err, gorm.ErrDuplicatedKey), "唯一键冲突应翻译为 gorm.ErrDuplicatedKey，得到: %v", err)
}

func TestOpen_DispatchesByDriver(t *testing.T) {
	t.Run("sqlite_opens", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "hermes.db")
		db, err := database.Open("sqlite", path)
		require.NoError(t, err)
		closeDB(t, db)
		require.NoError(t, db.Exec("SELECT 1").Error)
	})
	t.Run("unknown_driver_fails", func(t *testing.T) {
		_, err := database.Open("etcd", "whatever")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "database.driver")
	})
	t.Run("sqlite_missing_directory_created", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "x")
		db, err := database.Open("sqlite", filepath.Join(dir, "h.db"))
		require.NoError(t, err)
		closeDB(t, db)
		require.DirExists(t, dir)
	})
}

// PostgreSQL 只在设置了 HERMES_TEST_PG_DSN 时运行，没有配置时明确跳过，
// 让输出里能看到 SKIP 而不是悄悄通过。
func TestOpenPostgres_WhenDSNProvided(t *testing.T) {
	dsn := os.Getenv("HERMES_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("HERMES_TEST_PG_DSN 未设置：跳过 PostgreSQL 打开测试")
	}
	db, err := database.OpenPostgres(dsn)
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, db.Exec("SELECT 1").Error)
}

// 无需真实 PostgreSQL：坏 DSN 会在打开时立即连接失败，
// 覆盖 OpenPostgres 与错误包装路径。真实连通性由上面的 DSN 环境变量用例覆盖。
func TestOpenPostgres_BadDSN_Fails(t *testing.T) {
	_, err := database.OpenPostgres("postgres://hermes:hermes@127.0.0.1:1/hermes?sslmode=disable&connect_timeout=1")
	require.Error(t, err)
}
