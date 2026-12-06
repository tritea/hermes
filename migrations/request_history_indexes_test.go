// 迁移 00006 的包内测试：requests 与 claude_sessions 补上历史查询的
// 复合索引（P2-01）。不经 pkg/migrate，直接在事务里执行 up 函数。
package migrations

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/glebarez/go-sqlite" // 注册 database/sql 驱动 "sqlite"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUp00006_CreatesHistoryIndexes 迁移往返：版本 1 之后执行版本 6，
// requests 补两个复合索引、claude_sessions 补一个（按接入筛选），
// 旧表与旧行不动，只建索引（ADR-0003）。
func TestUp00006_CreatesHistoryIndexes(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mig6.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	require.NoError(t, SetDialect(goose.DialectSQLite3))

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00001(ctx, tx))
	require.NoError(t, tx.Commit())

	tx, err = db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00006(ctx, tx))
	require.NoError(t, tx.Commit())

	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='index' AND tbl_name IN ('requests', 'claude_sessions')`)
	require.NoError(t, err)
	defer rows.Close()
	got := map[string]bool{}
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		got[name] = true
	}
	require.NoError(t, rows.Err())
	for _, idx := range []string{
		"idx_requests_user_status_created_at",
		"idx_requests_user_session_created_at",
		"idx_claude_sessions_user_token",
	} {
		assert.True(t, got[idx], "缺少复合索引 %s", idx)
	}

	// 幂等：同一份快照再跑一遍不报错（重复迁移的兜底）。
	tx, err = db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00006(ctx, tx))
	require.NoError(t, tx.Commit())
}
