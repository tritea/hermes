// 迁移版本 18 的用例（票 65）：claude_sessions 补 follows_session_id 与
// view_only 两列和 follows 索引——先升 16 再升 18；旧行的 follows_session_id
// 为 NULL、view_only 为假。
package migrations

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	_ "github.com/glebarez/go-sqlite"
)

func TestUp00018_AddsViewOnlyColumnsAndFollowsIndex(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mig18.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	require.NoError(t, SetDialect("sqlite3"))

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00016(ctx, tx), "先升到版本 16")
	require.NoError(t, tx.Commit(), "版本 16 提交后才有可升级的表")

	now := "2026-01-01T00:00:00Z"
	_, err = db.Exec(`INSERT INTO claude_sessions
		(id, user_id, api_token_id, session_key, agent_id, state, first_seen_at, created_at)
		VALUES ('s-old', 'u1', 't1', 'key-old', '', 'running', ?, ?)`, now, now)
	require.NoError(t, err, "插入版本 16 时点的旧会话行")

	tx, err = db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00018(ctx, tx), "迁移应在事务内执行成功")
	require.NoError(t, tx.Commit(), "提交后表结构才真正落库")

	columns := map[string]bool{}
	rows, err := db.Query(`SELECT name FROM pragma_table_info('claude_sessions')`)
	require.NoError(t, err)
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		columns[name] = true
	}
	require.NoError(t, rows.Close())
	assert.Contains(t, columns, "follows_session_id", "缺少 follows_session_id 列")
	assert.Contains(t, columns, "view_only", "缺少 view_only 列")

	idxCols := []string{}
	idxRows, err := db.Query(`SELECT name FROM pragma_index_info('ix_claude_sessions_follows')`)
	require.NoError(t, err)
	for idxRows.Next() {
		var col string
		require.NoError(t, idxRows.Scan(&col))
		idxCols = append(idxCols, col)
	}
	require.NoError(t, idxRows.Close())
	require.NoError(t, idxRows.Err())
	assert.Equal(t, []string{"follows_session_id"}, idxCols, "follows 索引应覆盖 follows_session_id")

	// 旧行：follows_session_id 为 NULL，view_only 为假。
	var follows sql.NullString
	var viewOnly sql.NullInt64
	require.NoError(t, db.QueryRow(
		`SELECT follows_session_id, view_only FROM claude_sessions WHERE id = 's-old'`).
		Scan(&follows, &viewOnly))
	assert.False(t, follows.Valid, "旧行的 follows_session_id 应为 NULL")
	assert.True(t, viewOnly.Valid)
	assert.Equal(t, int64(0), viewOnly.Int64, "旧行的 view_only 应为假")
}
