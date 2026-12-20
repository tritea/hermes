// 迁移版本 17 的用例（票 64）：agent_messages 补消息幂等键列 source_uuid
// 与唯一索引 (claude_session_id, source_uuid)——列与索引存在；NULL 互不相
// 等（同一对话两条 NULL 允许）；同对话同 uuid 两条拒绝。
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

func TestUp00017_AddsSourceUUIDColumnAndUniqueIndex(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mig17.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	require.NoError(t, SetDialect("sqlite3"))

	// 先到版本 15 的形态再升 17：迁移路径是增量的（存量库升级）。
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00015(ctx, tx), "先升到版本 15")
	require.NoError(t, tx.Commit(), "版本 15 提交后才有可升级的表")
	tx, err = db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00017(ctx, tx), "迁移应在事务内执行成功")
	require.NoError(t, tx.Commit(), "提交后表结构才真正落库")

	// source_uuid 列存在。
	columns := map[string]bool{}
	rows, err := db.Query(`SELECT name FROM pragma_table_info('agent_messages')`)
	require.NoError(t, err)
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		columns[name] = true
	}
	require.NoError(t, rows.Close())
	assert.Contains(t, columns, "source_uuid", "缺少 source_uuid 列")

	// 唯一索引存在，列为 (claude_session_id, source_uuid)。
	idxCols := []string{}
	idxRows, err := db.Query(`SELECT name FROM pragma_index_info('ux_agent_messages_uuid')`)
	require.NoError(t, err)
	for idxRows.Next() {
		var col string
		require.NoError(t, idxRows.Scan(&col))
		idxCols = append(idxCols, col)
	}
	require.NoError(t, idxRows.Close())
	require.NoError(t, idxRows.Err())
	assert.Equal(t, []string{"claude_session_id", "source_uuid"}, idxCols,
		"唯一索引应是 (claude_session_id, source_uuid)")

	// 同一对话两条 NULL 允许（旧语义消息互不冲突）。
	now := "2026-01-01T00:00:00Z"
	_, err = db.Exec(`INSERT INTO agent_messages
		(id, claude_session_id, seq, role, content_type, text, created_at)
		VALUES ('m-a', 'sess1', 1, 'user', 'text', NULL, ?)`, now)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO agent_messages
		(id, claude_session_id, seq, role, content_type, text, created_at)
		VALUES ('m-b', 'sess1', 2, 'user', 'text', NULL, ?)`, now)
	require.NoError(t, err)

	// 带不同 uuid 的两条允许。
	_, err = db.Exec(`INSERT INTO agent_messages
		(id, claude_session_id, seq, role, content_type, text, created_at, source_uuid)
		VALUES ('m-c', 'sess1', 3, 'user', 'text', NULL, ?, 'u1#0')`, now)
	require.NoError(t, err)

	// 同对话同 uuid 的第二条拒绝（唯一索引兜底）。
	_, err = db.Exec(`INSERT INTO agent_messages
		(id, claude_session_id, seq, role, content_type, text, created_at, source_uuid)
		VALUES ('m-d', 'sess1', 4, 'user', 'text', NULL, ?, 'u1#0')`, now)
	require.Error(t, err, "同对话同 uuid 的第二条应被唯一索引拒绝")

	// 不同对话的同 uuid 允许（uuid 只在对话内唯一）。
	_, err = db.Exec(`INSERT INTO agent_messages
		(id, claude_session_id, seq, role, content_type, text, created_at, source_uuid)
		VALUES ('m-e', 'sess2', 1, 'user', 'text', NULL, ?, 'u1#0')`, now)
	require.NoError(t, err, "不同对话的同 uuid 应允许")
}
