// 迁移版本 11 的用例：agent_messages 表结构与 (claude_session_id, seq)
// 唯一约束成立（票 01，ADR-0013）。seq 是服务端分配的每会话自增序号，
// 唯一约束是并发兜底，也是“重放不落第二行”的最后一道闸。
package migrations

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	_ "github.com/glebarez/go-sqlite"
)

func TestUp00011_CreatesAgentMessagesTable(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mig11.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	require.NoError(t, SetDialect("sqlite3"))

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00011(ctx, tx), "迁移应在事务内执行成功")
	require.NoError(t, tx.Commit(), "提交后表结构才真正落库")

	// 表存在。
	var name string
	err = db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='agent_messages'`).Scan(&name)
	require.NoError(t, err, "agent_messages 表应存在")

	// 列齐全：id、claude_session_id、seq、role、content_type、text、created_at。
	columns := map[string]bool{}
	rows, err := db.Query(`SELECT name FROM pragma_table_info('agent_messages')`)
	require.NoError(t, err)
	for rows.Next() {
		var col string
		require.NoError(t, rows.Scan(&col))
		columns[col] = true
	}
	require.NoError(t, rows.Close())
	for _, col := range []string{"id", "claude_session_id", "seq", "role", "content_type", "text", "created_at"} {
		assert.True(t, columns[col], "缺少列 %s", col)
	}

	// (claude_session_id, seq) 唯一约束成立：重复 seq 插入被拒。
	now := "2026-01-01T00:00:00Z"
	insert := func(id string, seq int) error {
		_, err := db.Exec(`INSERT INTO agent_messages
			(id, claude_session_id, seq, role, content_type, text, created_at)
			VALUES (?, 'sess1', ?, 'user', 'text', NULL, ?)`, id, seq, now)
		return err
	}
	require.NoError(t, insert("m1", 1))
	require.NoError(t, insert("m2", 2), "同一会话 seq 递增应可插入")
	err = insert("m3", 1)
	require.Error(t, err, "同一会话重复 seq 应被唯一约束拒绝")

	// 不同会话互不干扰。
	_, err = db.Exec(`INSERT INTO agent_messages
		(id, claude_session_id, seq, role, content_type, text, created_at)
		VALUES ('m4', 'sess2', 1, 'user', 'text', NULL, ?)`, now)
	require.NoError(t, err, "不同会话各自从 1 起号")

	// claude_session_id 有独立索引（票内要求）：名字与列都能对上。
	indexRows, err := db.Query(`SELECT name, sql FROM sqlite_master WHERE type='index' AND tbl_name='agent_messages'`)
	require.NoError(t, err)
	defer indexRows.Close()
	seen := map[string]string{}
	for indexRows.Next() {
		var idxName, idxSQL sql.NullString
		require.NoError(t, indexRows.Scan(&idxName, &idxSQL))
		seen[idxName.String] = idxSQL.String
	}
	require.NoError(t, indexRows.Err())
	hasComposite := false
	for _, idxSQL := range seen {
		if strings.Contains(idxSQL, "claude_session_id") && strings.Contains(idxSQL, "seq") &&
			strings.Contains(strings.ToUpper(idxSQL), "UNIQUE") {
			hasComposite = true
		}
	}
	assert.True(t, hasComposite, "应存在 (claude_session_id, seq) 的唯一索引：%v", seen)
}
