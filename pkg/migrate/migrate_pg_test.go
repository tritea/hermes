package migrate_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
)

// TestUp_OnPostgres 用同一套迁移跑 PostgreSQL。
// 只在设置了 HERMES_TEST_PG_DSN 时运行（DSN 指向的库是专门的测试库，
// 可反复执行：迁移幂等）。
func TestUp_OnPostgres(t *testing.T) {
	dsn := os.Getenv("HERMES_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("HERMES_TEST_PG_DSN 未设置：跳过 PostgreSQL 迁移测试")
	}
	db, err := database.OpenPostgres(dsn)
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	sqlDB, err := db.DB()
	require.NoError(t, err)
	provider, err := migrate.NewProvider("postgres", sqlDB)
	require.NoError(t, err)
	ctx := t.Context()

	results, err := migrate.Up(ctx, provider)
	require.NoError(t, err)
	assert.NotEmpty(t, results, "首次运行应应用迁移")

	results, err = migrate.Up(ctx, provider)
	require.NoError(t, err)
	assert.Empty(t, results, "重复运行应幂等")

	assert.NoError(t, migrate.EnsureUpToDate(ctx, provider))

	for _, table := range v1Tables {
		hasTable := sqlDB.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM information_schema.tables WHERE table_name = $1", table)
		var count int
		require.NoError(t, hasTable.Scan(&count), "查询表 %s 是否存在", table)
		assert.Equal(t, 1, count, "缺少表 %s", table)
	}
}
