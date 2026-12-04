// 迁移包自身的测试：不经 pkg/migrate，直接在事务里执行 up 函数，
// 验证 GORM 会话包装与表结构成立。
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

func TestUp00001_CreatesV1TablesInsideTx(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mig.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()

	require.NoError(t, SetDialect(goose.DialectSQLite3))
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00001(ctx, tx), "迁移应在事务内执行成功")
	require.NoError(t, tx.Commit(), "提交后表结构才真正落库")

	rows, err := db.Query("SELECT name FROM sqlite_master WHERE type='table'")
	require.NoError(t, err)
	defer rows.Close()
	got := map[string]bool{}
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		got[name] = true
	}
	require.NoError(t, rows.Err())
	for _, table := range []string{"users", "email_codes", "password_resets", "login_sessions",
		"api_tokens", "claude_sessions", "requests", "notices", "instructions",
		"hook_events", "user_events", "notification_outbox", "push_subscriptions",
		"user_settings", "audit_log", "system_settings"} {
		assert.True(t, got[table], "缺少表 %s", table)
	}
}

func TestSetDialect_RejectsUnknown(t *testing.T) {
	err := SetDialect(goose.Dialect("mysql"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported dialect")
}
