// 迁移版本 15 的用例（票 33）：agent_messages 补 origin 列——列存在、带默
// 认空串（存量行读回空=实时会话流），唯一约束不受影响。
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

func TestUp00015_AddsOriginColumn(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mig15.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	require.NoError(t, SetDialect("sqlite3"))

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00015(ctx, tx), "迁移应在事务内执行成功")
	require.NoError(t, tx.Commit(), "提交后表结构才真正落库")

	// origin 列存在（默认值由下一节的插入行为验证：不带 origin 插入读回空串）。
	columns := map[string]bool{}
	rows, err := db.Query(`SELECT name FROM pragma_table_info('agent_messages')`)
	require.NoError(t, err)
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		columns[name] = true
	}
	require.NoError(t, rows.Close())
	assert.Contains(t, columns, "origin", "缺少 origin 列")

	// 存量行为：不带 origin 插入读回空串；带 local_window 插入读回标注。
	now := "2026-01-01T00:00:00Z"
	_, err = db.Exec(`INSERT INTO agent_messages
		(id, claude_session_id, seq, role, content_type, text, created_at)
		VALUES ('m-old', 'sess1', 1, 'user', 'text', NULL, ?)`, now)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO agent_messages
		(id, claude_session_id, seq, role, content_type, text, created_at, origin)
		VALUES ('m-new', 'sess1', 2, 'user', 'text', NULL, ?, 'local_window')`, now)
	require.NoError(t, err)
	var got string
	require.NoError(t, db.QueryRow(`SELECT origin FROM agent_messages WHERE id='m-new'`).Scan(&got))
	assert.Equal(t, "local_window", got)
	require.NoError(t, db.QueryRow(`SELECT origin FROM agent_messages WHERE id='m-old'`).Scan(&got))
	assert.Empty(t, got, "存量形态读回空串")
}
