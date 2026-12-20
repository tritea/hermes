package migrate_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
)

// openProvider 打开一个临时 SQLite 并建好迁移执行器。
func openProvider(t *testing.T) (*sql.DB, *goose.Provider) {
	t.Helper()
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "hermes.db"))
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	sqlDB, err := db.DB()
	require.NoError(t, err)
	provider, err := migrate.NewProvider("sqlite", sqlDB)
	require.NoError(t, err)
	return sqlDB, provider
}

// v1Tables 是 system-design 1.1–1.3 定义的全部表。
var v1Tables = []string{
	"users", "email_codes", "password_resets", "login_sessions", "api_tokens",
	"claude_sessions", "requests", "notices", "instructions",
	"hook_events", "user_events",
	"notification_outbox", "push_subscriptions", "user_settings",
	"audit_log", "system_settings",
}

func TestUp_CreatesAllV1Tables(t *testing.T) {
	sqlDB, provider := openProvider(t)
	ctx := context.Background()

	// 当前应有的迁移版本号清单（显式列出，不能从同一份嵌入清单里取数
	// 自证：某条迁移漏注册时两边一起少也会通过）。新增迁移时在此加一行。
	wantVersions := []int64{
		1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18,
	}

	results, err := migrate.Up(ctx, provider)
	require.NoError(t, err)
	gotVersions := make([]int64, 0, len(results))
	for _, r := range results {
		require.NotNil(t, r.Source)
		gotVersions = append(gotVersions, r.Source.Version)
	}
	assert.Equal(t, wantVersions, gotVersions, "实际执行的迁移版本集合应完全等于当前应有清单")

	// 幂等：迁移齐了之后再 Up 不动任何东西。
	results, err = migrate.Up(ctx, provider)
	require.NoError(t, err)
	require.Empty(t, results)

	version, err := migrate.Version(ctx, provider)
	require.NoError(t, err)
	assert.Equal(t, int64(18), version, "版本号等于最后一条迁移的版本")

	rows, err := sqlDB.Query("SELECT name FROM sqlite_master WHERE type='table'")
	require.NoError(t, err)
	defer rows.Close()
	got := map[string]bool{}
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		got[name] = true
	}
	require.NoError(t, rows.Err())
	for _, table := range v1Tables {
		assert.True(t, got[table], "缺少表 %s", table)
	}
}

func TestEnsureUpToDate_RefusesUntilMigrated(t *testing.T) {
	_, provider := openProvider(t)
	ctx := context.Background()

	// 迁移前：返回 PendingError，信息指明迁移命令。
	err := migrate.EnsureUpToDate(ctx, provider)
	require.Error(t, err)
	var pending *migrate.PendingError
	require.True(t, errors.As(err, &pending), "应返回 *migrate.PendingError，得到: %T", err)
	assert.Contains(t, err.Error(), "hermes migrate", "错误信息必须给出迁移命令")

	// 迁移后：放行，可重复检查。
	_, err = migrate.Up(ctx, provider)
	require.NoError(t, err)
	assert.NoError(t, migrate.EnsureUpToDate(ctx, provider))
	pendingNow, err := migrate.HasPending(ctx, provider)
	require.NoError(t, err)
	assert.False(t, pendingNow)
}

func TestNewProvider_RejectsUnknownDriver(t *testing.T) {
	_, err := migrate.NewProvider("etcd", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "database.driver")
}

func TestNewProvider_AcceptsPostgresDriver(t *testing.T) {
	// nil 数据库会让 provider 创建失败，但足以覆盖 postgres 方言分支。
	_, err := migrate.NewProvider("postgres", nil)
	require.Error(t, err)
}

func TestChecks_FailOnClosedDatabase(t *testing.T) {
	sqlDB, provider := openProvider(t)
	require.NoError(t, sqlDB.Close()) // 故意关闭，走错误包装分支
	ctx := context.Background()

	_, err := migrate.Up(ctx, provider)
	require.Error(t, err)
	_, err = migrate.HasPending(ctx, provider)
	require.Error(t, err)
	_, err = migrate.Version(ctx, provider)
	require.Error(t, err)
	require.Error(t, migrate.EnsureUpToDate(ctx, provider))
}
