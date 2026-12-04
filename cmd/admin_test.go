package cmd

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/database"
)

// runAdmin 执行一次 admin 子命令：注入 stdin/stdout，返回合并输出。
func runAdmin(t *testing.T, dir string, stdin io.Reader, args ...string) (string, error) {
	t.Helper()
	root := NewRootCmd()
	root.SetArgs(append([]string{"--config", writeTempConfig(t, dir)}, args...))
	root.SetIn(stdin)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	err := root.Execute()
	return out.String(), err
}

// openAdminDB 直接打开配置里的 SQLite，断言库内状态。
func openAdminDB(t *testing.T, dir string) *gorm.DB {
	t.Helper()
	db, err := databaseOpen(t, filepath.ToSlash(filepath.Join(dir, "hermes.db")))
	require.NoError(t, err)
	return db
}

func TestAdminUserAdd_CreatesVerifiedActiveUser(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, runMigrateOnly(t, dir))

	out, err := runAdmin(t, dir, strings.NewReader("pw-12345678\n"),
		"admin", "user", "add", "--email", "root@example.com", "--role", "admin", "--password-stdin")
	require.NoError(t, err)
	assert.Contains(t, out, "root@example.com")

	db := openAdminDB(t, dir)
	defer closeDB(t, db)
	var u model.User
	require.NoError(t, db.Where("email = ?", "root@example.com").First(&u).Error)
	assert.Equal(t, model.UserRoleAdmin, u.Role, "admin 角色应落库")
	assert.Equal(t, model.UserStatusActive, u.Status, "CLI 创建的用户直接 active")
	require.NotNil(t, u.EmailVerifiedAt, "CLI 创建的用户直接是已验证状态")
	var settings model.UserSettings
	require.NoError(t, db.Where("user_id = ?", u.ID).First(&settings).Error, "应同时创建默认设置行")
}

func TestAdminUserAdd_RequiresPasswordFromStdin(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, runMigrateOnly(t, dir))
	_, err := runAdmin(t, dir, strings.NewReader(""), "admin", "user", "add",
		"--email", "x@example.com", "--password-stdin")
	require.Error(t, err, "空口令必须报错")
	_, err = runAdmin(t, dir, strings.NewReader("pw-12345678\n"),
		"admin", "user", "add", "--email", "x@example.com")
	require.Error(t, err, "没有 --password-stdin 必须报错")
}

func TestAdminUserAdd_EnforcesPasswordRules(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, runMigrateOnly(t, dir))
	_, err := runAdmin(t, dir, strings.NewReader("short\n"),
		"admin", "user", "add", "--email", "x@example.com", "--role", "admin", "--password-stdin")
	require.Error(t, err, "过短口令必须报错")

	_, err = runAdmin(t, dir, strings.NewReader("x@example.com\n"),
		"admin", "user", "add", "--email", "x@example.com", "--role", "admin", "--password-stdin")
	require.Error(t, err, "口令与邮箱相同必须报错")

	_, err = runAdmin(t, dir, strings.NewReader("pw-12345678\n"),
		"admin", "user", "add", "--email", "x@example.com", "--role", "owner", "--password-stdin")
	require.Error(t, err, "未知角色必须报错")
}

func TestAdminUserList_ShowsAllUsers(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, runMigrateOnly(t, dir))
	_, err := runAdmin(t, dir, strings.NewReader("pw-12345678\n"),
		"admin", "user", "add", "--email", "a@example.com", "--password-stdin")
	require.NoError(t, err)
	_, err = runAdmin(t, dir, strings.NewReader("pw-12345678\n"),
		"admin", "user", "add", "--email", "b@example.com", "--role", "user", "--password-stdin")
	require.NoError(t, err)

	out, err := runAdmin(t, dir, strings.NewReader(""), "admin", "user", "list")
	require.NoError(t, err)
	assert.Contains(t, out, "a@example.com")
	assert.Contains(t, out, "b@example.com")
	assert.Contains(t, out, "ID", "表头应存在")
}

func TestAdminUserSetStatus_TogglesAndGuardsLastAdmin(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, runMigrateOnly(t, dir))
	_, err := runAdmin(t, dir, strings.NewReader("pw-12345678\n"),
		"admin", "user", "add", "--email", "root@example.com", "--role", "admin", "--password-stdin")
	require.NoError(t, err)

	// 唯一的管理员不能被停用。
	_, err = runAdmin(t, dir, strings.NewReader(""), "admin", "user", "set-status",
		"--email", "root@example.com", "--status", "disabled")
	require.Error(t, err, "不能停用最后一个 active 管理员")

	// 加第二个管理员后可以停用第一个。
	_, err = runAdmin(t, dir, strings.NewReader("pw-12345678\n"),
		"admin", "user", "add", "--email", "root2@example.com", "--role", "admin", "--password-stdin")
	require.NoError(t, err)
	out, err := runAdmin(t, dir, strings.NewReader(""), "admin", "user", "set-status",
		"--email", "root@example.com", "--status", "disabled")
	require.NoError(t, err)
	assert.Contains(t, out, "disabled")

	db := openAdminDB(t, dir)
	defer closeDB(t, db)
	var u model.User
	require.NoError(t, db.Where("email = ?", "root@example.com").First(&u).Error)
	assert.Equal(t, model.UserStatusDisabled, u.Status)

	// 审计行：user.disabled，操作者为空（命令行）。
	var audit model.AuditEntry
	require.NoError(t, db.Where("action = ?", model.AuditUserDisabled).First(&audit).Error)
	assert.Equal(t, u.ID, audit.TargetID)
	assert.Empty(t, audit.UserID, "命令行动作的审计操作者为空")

	// 再启用回来。
	_, err = runAdmin(t, dir, strings.NewReader(""), "admin", "user", "set-status",
		"--email", "root@example.com", "--status", "active")
	require.NoError(t, err)
	require.NoError(t, db.Where("email = ?", "root@example.com").First(&u).Error)
	assert.Equal(t, model.UserStatusActive, u.Status)
}

func TestAdmin_WithoutSubcommand_ShowsHelp(t *testing.T) {
	root := NewRootCmd()
	root.SetArgs([]string{"admin"})
	require.NoError(t, root.Execute(), "admin 无子命令时显示帮助")
}

// runMigrateOnly 先跑迁移，保证 admin 命令面对最新结构的库。
func runMigrateOnly(t *testing.T, dir string) error {
	t.Helper()
	root := NewRootCmd()
	root.SetArgs([]string{"--config", writeTempConfig(t, dir), "migrate"})
	return root.Execute()
}

// databaseOpen 打开测试数据库：cmd 包的黑盒断言直接用 pkg/database。
func databaseOpen(t *testing.T, dsn string) (*gorm.DB, error) {
	t.Helper()
	return database.Open("sqlite", dsn)
}

// closeDB 关闭连接池。
func closeDB(t *testing.T, db *gorm.DB) {
	t.Helper()
	if sqlDB, err := db.DB(); err == nil {
		_ = sqlDB.Close()
	}
}
