package dbtx_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

func openTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "dbtx.db")), &gorm.Config{})
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, db.Exec("CREATE TABLE nums (id INTEGER PRIMARY KEY, v INTEGER NOT NULL)").Error)
	return db
}

func countRows(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var count int64
	require.NoError(t, db.Raw("SELECT COUNT(*) FROM nums").Scan(&count).Error)
	return count
}

func TestWithinTx_CommitsOnSuccess(t *testing.T) {
	db := openTestDB(t)
	err := dbtx.WithinTx(context.Background(), db, func(ctx context.Context) error {
		return dbtx.From(ctx, db).Exec("INSERT INTO nums (v) VALUES (1)").Error
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), countRows(t, db))
}

func TestWithinTx_RollsBackOnError(t *testing.T) {
	db := openTestDB(t)
	boom := assert.AnError
	err := dbtx.WithinTx(context.Background(), db, func(ctx context.Context) error {
		require.NoError(t, dbtx.From(ctx, db).Exec("INSERT INTO nums (v) VALUES (1)").Error)
		return boom
	})
	require.ErrorIs(t, err, boom)
	assert.Equal(t, int64(0), countRows(t, db), "出错时写入应当回滚")
}

func TestWithinTx_Nested_JoinsOuterTx(t *testing.T) {
	db := openTestDB(t)
	err := dbtx.WithinTx(context.Background(), db, func(ctx context.Context) error {
		// 嵌套调用不得再开一层事务：通过“外层出错则嵌套写入一并回滚”
		// 证明内外两条写入同属一个事务。
		if err := dbtx.WithinTx(ctx, db, func(nested context.Context) error {
			return dbtx.From(nested, db).Exec("INSERT INTO nums (v) VALUES (2)").Error
		}); err != nil {
			return err
		}
		return assert.AnError // 外层失败：嵌套写入必须一起回滚
	})
	require.Error(t, err)
	assert.Equal(t, int64(0), countRows(t, db), "嵌套写入应与外层同事务，一并回滚")
}

func TestFrom_WithoutTx_ReturnsDefaultConnection(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	got := dbtx.From(ctx, db)
	require.NoError(t, got.Exec("INSERT INTO nums (v) VALUES (3)").Error)
	assert.Equal(t, int64(1), countRows(t, db))
}

func TestHasTx_ReportsTransactionPresence(t *testing.T) {
	db := openTestDB(t)
	assert.False(t, dbtx.HasTx(context.Background()), "裸 context 不带事务")

	require.NoError(t, dbtx.WithinTx(context.Background(), db, func(ctx context.Context) error {
		assert.True(t, dbtx.HasTx(ctx), "WithinTx 的回调里带事务")
		return nil
	}))
}
