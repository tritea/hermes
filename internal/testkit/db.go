// 黑盒测试的数据库缝：默认用临时 SQLite 文件；设置了 HERMES_TEST_PG_DSN
// 时改在 PostgreSQL 上跑同一套用例（testing.md 第 3 节）。
package testkit

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/pkg/database"
)

// OpenDB 返回本用例专用的数据库与可重开的连接串：HERMES_TEST_PG_DSN
// 非空时在 PostgreSQL 上创建独立库并在 Cleanup 时删除，否则用临时
// SQLite 文件。返回的 DSN 供命令行测试缝（AddAdminUser）用另一条
// 连接打开同一个库。
func OpenDB(t *testing.T) (*gorm.DB, string) {
	t.Helper()
	if dsn := os.Getenv("HERMES_TEST_PG_DSN"); dsn != "" {
		t.Log("HERMES_TEST_PG_DSN 已设置：黑盒用例跑在 PostgreSQL 上")
		return openPostgres(t, dsn)
	}
	path := filepath.Join(t.TempDir(), "hermes.db")
	db, err := database.OpenSQLite(path)
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db, "sqlite:" + path
}

// pgTestURLs 从服务器 DSN 推导出两条连接串：一条连到服务器默认库
// （用于 CREATE/DROP），一条连到随机命名的独立测试库。纯函数，便于单测。
func pgTestURLs(dsn string) (adminURL, testURL, dbName string, err error) {
	serverURL, parseErr := url.Parse(dsn)
	if parseErr != nil {
		return "", "", "", fmt.Errorf("failed to parse HERMES_TEST_PG_DSN: %w", parseErr)
	}
	dbName = "hermes_it_" + uuid.NewString()[:8]
	admin := *serverURL
	admin.Path = "postgres"
	test := *serverURL
	test.Path = dbName
	return admin.String(), test.String(), dbName, nil
}

// openPostgres 以 DSN 连上服务器，创建独立库 hermes_it_<随机>，
// 用例结束后关闭连接并 DROP，互不干扰。要求该账号有 CREATEDB 权限。
func openPostgres(t *testing.T, dsn string) (*gorm.DB, string) {
	t.Helper()
	adminURL, testURL, dbName, err := pgTestURLs(dsn)
	require.NoError(t, err)
	admin, err := database.OpenPostgres(adminURL)
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := admin.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	require.NoError(t, admin.Exec(fmt.Sprintf(`CREATE DATABASE %q`, dbName)).Error)
	db, err := database.OpenPostgres(testURL)
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
		_ = admin.Exec(fmt.Sprintf(`DROP DATABASE IF EXISTS %q WITH (FORCE)`, dbName)).Error
	})
	return db, testURL
}
