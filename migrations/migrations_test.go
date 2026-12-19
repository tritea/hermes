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

// TestUp00004_AddsPolicyColumnsToExistingRows 迁移往返：先执行版本 1 并插入
// 已有行，再执行版本 4，验证新列存在且旧行取到默认值（ADR-0003）。
func TestUp00004_AddsPolicyColumnsToExistingRows(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mig4.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	require.NoError(t, SetDialect(goose.DialectSQLite3))

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00001(ctx, tx))
	require.NoError(t, tx.Commit())

	now := "2026-01-01T00:00:00Z"
	_, err = db.Exec(`INSERT INTO api_tokens
		(id, user_id, name, public_id, secret_hash, purpose, last_used_ip, created_at)
		VALUES ('t1', 'u1', '旧 Token', 'pub1', X'00', 'hooks', '', ?)`, now)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO user_settings (user_id, updated_at, created_at)
		VALUES ('u1', ?, ?)`, now, now)
	require.NoError(t, err)

	tx, err = db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00004(ctx, tx))
	require.NoError(t, tx.Commit())

	var watch bool
	var eventPolicy string
	var hold int
	require.NoError(t, db.QueryRow(`SELECT watch_mode, event_policy, stop_hold_seconds
		FROM api_tokens WHERE id = 't1'`).Scan(&watch, &eventPolicy, &hold))
	assert.False(t, watch, "旧 Token 值守默认关闭")
	assert.Empty(t, eventPolicy, "空策略文本等价于全部接入")
	assert.Equal(t, 60, hold, "旧 Token 挂起默认 60 秒")

	var cap int
	require.NoError(t, db.QueryRow(`SELECT notify_hourly_cap FROM user_settings WHERE user_id = 'u1'`).Scan(&cap))
	assert.Equal(t, 30, cap, "旧设置行节流上限默认 30")
}

// TestUp00005_AddsNoticeHoldEndedAt 迁移往返：版本 1 之后执行版本 5，
// notices 表补上 hold_ended_at（值守挂起到点，ADR-0007、票 02）。
func TestUp00005_AddsNoticeHoldEndedAt(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mig5.db"))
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
	require.NoError(t, up00005(ctx, tx))
	require.NoError(t, tx.Commit())

	var name string
	require.NoError(t, db.QueryRow(
		`SELECT name FROM pragma_table_info('notices') WHERE name = 'hold_ended_at'`).Scan(&name))
	assert.Equal(t, "hold_ended_at", name)
}

// TestUp00007_AddsSessionTitle 迁移往返：版本 1 之后执行版本 7，
// claude_sessions 表补上 title（用户自定义的会话标题，票 P2-02），
// 旧行取默认空串（界面回退项目名）。
func TestUp00007_AddsSessionTitle(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mig7.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	require.NoError(t, SetDialect(goose.DialectSQLite3))

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00001(ctx, tx))
	require.NoError(t, tx.Commit())

	now := "2026-01-01T00:00:00Z"
	_, err = db.Exec(`INSERT INTO claude_sessions
		(id, user_id, api_token_id, session_key, agent_id, state, first_seen_at, created_at)
		VALUES ('s1', 'u1', 't1', 'key-1', '', 'running', ?, ?)`, now, now)
	require.NoError(t, err)

	tx, err = db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00007(ctx, tx))
	require.NoError(t, tx.Commit())

	var name string
	require.NoError(t, db.QueryRow(
		`SELECT name FROM pragma_table_info('claude_sessions') WHERE name = 'title'`).Scan(&name))
	assert.Equal(t, "title", name)

	var title string
	require.NoError(t, db.QueryRow(`SELECT title FROM claude_sessions WHERE id = 's1'`).Scan(&title))
	assert.Empty(t, title, "旧会话行的标题为空，界面回退项目名")
}

// TestUp00009_AddsSettingsTemplates 迁移往返：版本 1 之后执行版本 9，
// user_settings 补上两组快捷文案模板列（票 P2-04），旧行为空。
func TestUp00009_AddsSettingsTemplates(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mig9.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	require.NoError(t, SetDialect(goose.DialectSQLite3))

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00001(ctx, tx))
	require.NoError(t, tx.Commit())

	now := "2026-01-01T00:00:00Z"
	_, err = db.Exec(`INSERT INTO user_settings (user_id, updated_at, created_at)
		VALUES ('u1', ?, ?)`, now, now)
	require.NoError(t, err)

	tx, err = db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00009(ctx, tx))
	require.NoError(t, tx.Commit())

	for _, column := range []string{"reject_templates", "instruction_templates"} {
		var name string
		require.NoError(t, db.QueryRow(
			`SELECT name FROM pragma_table_info('user_settings') WHERE name = ?`, column).Scan(&name))
		assert.Equal(t, column, name)
	}

	var blob []byte
	require.NoError(t, db.QueryRow(`SELECT reject_templates FROM user_settings WHERE user_id = 'u1'`).Scan(&blob))
	assert.Empty(t, blob, "旧设置行没有模板")
}

// TestUp00012_AddsTurnNoticeIdleMinutes 迁移往返：版本 1 之后执行版本 12，
// user_settings 补上 turn_notice_idle_minutes（一轮结束提醒的在场阈值，
// 票 14），旧行取默认 10。
func TestUp00012_AddsTurnNoticeIdleMinutes(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mig12.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	require.NoError(t, SetDialect(goose.DialectSQLite3))

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00001(ctx, tx))
	require.NoError(t, tx.Commit())

	now := "2026-01-01T00:00:00Z"
	_, err = db.Exec(`INSERT INTO user_settings (user_id, updated_at, created_at)
		VALUES ('u1', ?, ?)`, now, now)
	require.NoError(t, err)

	tx, err = db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00012(ctx, tx))
	require.NoError(t, tx.Commit())

	var name string
	require.NoError(t, db.QueryRow(
		`SELECT name FROM pragma_table_info('user_settings') WHERE name = 'turn_notice_idle_minutes'`).Scan(&name))
	assert.Equal(t, "turn_notice_idle_minutes", name)

	var threshold int
	require.NoError(t, db.QueryRow(`SELECT turn_notice_idle_minutes FROM user_settings WHERE user_id = 'u1'`).Scan(&threshold))
	assert.Equal(t, 10, threshold, "旧设置行的在场阈值默认 10")
}

// TestUp00013_AddsStepUpGuardColumns 迁移往返：版本 1 之后插入已有行，
// 再执行版本 13，验证三张表的新列存在且旧行取到安全默认值（票 26）：
// 已有验证码一律是 verify_email，解锁态与锁定态为空，失败计数为 0。
func TestUp00013_AddsStepUpGuardColumns(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mig13.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	require.NoError(t, SetDialect(goose.DialectSQLite3))

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00001(ctx, tx))
	require.NoError(t, tx.Commit())

	now := "2026-01-01T00:00:00Z"
	_, err = db.Exec(`INSERT INTO users
		(id, email, password_hash, role, status, created_at, updated_at)
		VALUES ('u1', 'old@example.com', 'hash', 'user', 'active', ?, ?)`, now, now)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO email_codes
		(id, user_id, code_hash, attempts, expires_at, created_at)
		VALUES ('c1', 'u1', 'hash', 0, ?, ?)`, now, now)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO login_sessions
		(id, user_id, family_id, refresh_hash, user_agent, ip, last_seen_at, expires_at, created_at)
		VALUES ('s1', 'u1', 's1', 'rh', 'ua', '1.1.1.1', ?, ?, ?)`, now, now, now)
	require.NoError(t, err)

	tx, err = db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00013(ctx, tx))
	require.NoError(t, tx.Commit())

	for table, columns := range map[string][]string{
		"email_codes":    {"purpose", "login_session_id"},
		"login_sessions": {"step_up_verified_until"},
		"users":          {"step_up_fail_count", "step_up_locked_until"},
	} {
		for _, column := range columns {
			var name string
			require.NoError(t, db.QueryRow(
				`SELECT name FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&name))
			assert.Equal(t, column, name, "%s 缺少列 %s", table, column)
		}
	}

	var purpose, loginSessionID string
	require.NoError(t, db.QueryRow(`SELECT purpose, login_session_id FROM email_codes WHERE id = 'c1'`).
		Scan(&purpose, &loginSessionID))
	assert.Equal(t, "verify_email", purpose, "旧验证码按注册激活用途处理")
	assert.Empty(t, loginSessionID)

	var failCount int
	var lockedUntil, verifiedUntil any
	require.NoError(t, db.QueryRow(`SELECT step_up_fail_count, step_up_locked_until FROM users WHERE id = 'u1'`).
		Scan(&failCount, &lockedUntil))
	assert.Zero(t, failCount, "旧用户的二次验证失败计数默认 0")
	assert.Nil(t, lockedUntil)
	require.NoError(t, db.QueryRow(`SELECT step_up_verified_until FROM login_sessions WHERE id = 's1'`).
		Scan(&verifiedUntil))
	assert.Nil(t, verifiedUntil, "旧登录没有解锁态")
}

// TestUp00016_AddsSessionEffort 迁移往返：版本 1 之后插入已有会话行，再
// 执行版本 16，验证 effort 列存在且旧行取默认空串（票 58）。
func TestUp00016_AddsSessionEffort(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mig16.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	require.NoError(t, SetDialect(goose.DialectSQLite3))

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00001(ctx, tx))
	require.NoError(t, tx.Commit())

	now := "2026-01-01T00:00:00Z"
	_, err = db.Exec(`INSERT INTO claude_sessions
		(id, user_id, api_token_id, session_key, agent_id, model, state, first_seen_at, created_at)
		VALUES ('s1', 'u1', 't1', 'key-1', '', 'sonnet', 'idle', ?, ?)`, now, now)
	require.NoError(t, err)

	tx, err = db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00016(ctx, tx))
	require.NoError(t, tx.Commit())

	var name string
	require.NoError(t, db.QueryRow(
		`SELECT name FROM pragma_table_info('claude_sessions') WHERE name = 'effort'`).Scan(&name))
	assert.Equal(t, "effort", name)

	var effort string
	require.NoError(t, db.QueryRow(`SELECT effort FROM claude_sessions WHERE id = 's1'`).Scan(&effort))
	assert.Empty(t, effort, "旧会话行推理强度为空（不传 --effort）")
}

// TestUp00014_AddsLoginRegionGuardColumns 迁移往返：版本 1 之后插入已有
// 用户，再执行版本 14，验证可信地区与地区验证锁定列存在且旧行取到安全
// 默认值（票 25）：地区为空（首次公网登录时记录），失败计数 0，锁定为空。
func TestUp00014_AddsLoginRegionGuardColumns(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mig14.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	require.NoError(t, SetDialect(goose.DialectSQLite3))

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00001(ctx, tx))
	require.NoError(t, tx.Commit())

	now := "2026-01-01T00:00:00Z"
	_, err = db.Exec(`INSERT INTO users
		(id, email, password_hash, role, status, created_at, updated_at)
		VALUES ('u1', 'old@example.com', 'hash', 'user', 'active', ?, ?)`, now, now)
	require.NoError(t, err)

	tx, err = db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, up00014(ctx, tx))
	require.NoError(t, tx.Commit())

	for _, column := range []string{
		"trusted_region", "trusted_region_label", "region_fail_count", "region_locked_until",
	} {
		var name string
		require.NoError(t, db.QueryRow(
			`SELECT name FROM pragma_table_info('users') WHERE name = ?`, column).Scan(&name))
		assert.Equal(t, column, name, "users 缺少列 %s", column)
	}

	var region, label string
	var failCount int
	var lockedUntil any
	require.NoError(t, db.QueryRow(`SELECT trusted_region, trusted_region_label, region_fail_count, region_locked_until
		FROM users WHERE id = 'u1'`).Scan(&region, &label, &failCount, &lockedUntil))
	assert.Empty(t, region, "旧用户首次公网登录时才会记录可信地区")
	assert.Empty(t, label)
	assert.Zero(t, failCount, "旧用户的地区验证失败计数默认 0")
	assert.Nil(t, lockedUntil)
}
