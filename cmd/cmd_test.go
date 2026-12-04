// 命令行入口的黑盒用例：不 spawn 进程，直接经 cobra 走到 RunE。
package cmd

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testMasterKey 是命令行用例用的确定测试主密钥：32 字节、标准 base64。
var testMasterKey = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))

// testJWTSecret 是命令行用例用的确定测试密钥：47 字节。
var testJWTSecret = "testkit-jwt-secret-0123456789abcdef0123456789abcdef"

// writeTempConfig 写一份完整合法的配置：工单 02 起启动校验要求
// 密钥、public_url 与 SMTP 全部就位。
func writeTempConfig(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "config.yaml")
	// YAML 双引号串里反斜杠是转义字符，Windows 路径改用斜杠并单引号包裹。
	dsn := filepath.ToSlash(filepath.Join(dir, "hermes.db"))
	body := "server:\n" +
		"  public_url: \"https://hermes.test\"\n" +
		"database:\n" +
		"  driver: sqlite\n" +
		"  dsn: '" + dsn + "'\n" +
		"auth:\n" +
		"  jwt_secret: \"" + testJWTSecret + "\"\n" +
		"mail:\n" +
		"  smtp:\n" +
		"    host: \"smtp.test\"\n" +
		"    port: 587\n" +
		"    from: \"Hermes <no-reply@hermes.test>\"\n" +
		"    encryption: starttls\n" +
		"crypto:\n" +
		"  active_key: \"k1\"\n" +
		"  master_keys:\n" +
		"    k1: \"" + testMasterKey + "\"\n" +
		"registration:\n" +
		"  mode: open\n"
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

func TestMigrate_AppliesToFreshDatabaseAndIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	cfgPath := writeTempConfig(t, dir)

	root := NewRootCmd()
	root.SetArgs([]string{"migrate", "--config", cfgPath})
	require.NoError(t, root.Execute(), "首次迁移应成功")

	root = NewRootCmd()
	root.SetArgs([]string{"migrate", "--config", cfgPath})
	require.NoError(t, root.Execute(), "重复迁移应幂等")
}

func TestServe_RefusesWhenMigrationsPending(t *testing.T) {
	dir := t.TempDir()
	root := NewRootCmd()
	root.SetArgs([]string{"serve", "--config", writeTempConfig(t, dir)})
	err := root.Execute()
	require.Error(t, err, "有未执行迁移时 serve 必须拒绝启动")
	assert.Contains(t, err.Error(), "hermes migrate", "错误信息应给出迁移命令")
}

func TestRootCmd_NoArgs_ShowsHelp(t *testing.T) {
	root := NewRootCmd()
	root.SetArgs([]string{})
	require.NoError(t, root.Execute())
}

func TestAdminUser_WithoutSubcommand_ShowsHelp(t *testing.T) {
	// user 子命令组没有自己的动作：只显示帮助。
	root := NewRootCmd()
	root.SetArgs([]string{"admin", "user"})
	require.NoError(t, root.Execute(), "admin user 无子命令时显示帮助")
}

// ctx 取消后 serveHTTP 应当优雅退出并返回 nil，不需要真的发信号。
func TestServeHTTP_StopsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	done := make(chan error, 1)
	go func() {
		done <- serveHTTP(ctx, "127.0.0.1", 0, http.NewServeMux(), logger)
	}()
	time.Sleep(100 * time.Millisecond) // 等监听起来
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("取消 ctx 后 serveHTTP 应当返回")
	}
}

// 数据库连不上时 serve 必须拒绝启动，而不是起一个空服务。
func TestServe_RefusesUnreachableDatabase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	dsn := "postgres://h:h@127.0.0.1:1/hermes?sslmode=disable&connect_timeout=1"
	body := strings.Replace(writeTempConfig(t, dir), "hermes.db", "unused.db", 1)
	body = strings.Replace(body, "driver: sqlite", "driver: postgres", 1)
	body = strings.Replace(body, "dsn: '", "dsn: \"", 1)
	body = strings.Replace(body, "'\n", "\"\n", 1)
	body = strings.Replace(body, "unused.db", dsn, 1)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	root := NewRootCmd()
	root.SetArgs([]string{"serve", "--config", path})
	err := root.Execute()
	require.Error(t, err, "数据库不可达时 serve 必须拒绝启动")
}

func TestLoadConfig_FallsBackToEnvWhenDefaultFileMissing(t *testing.T) {
	// 没有默认配置文件时用环境变量凑齐全部必填项：容器里只用环境变量部署。
	t.Setenv("HERMES_DATABASE_DSN", filepath.Join(t.TempDir(), "env.db"))
	t.Setenv("HERMES_AUTH_JWT_SECRET", testJWTSecret)
	t.Setenv("HERMES_SERVER_PUBLIC_URL", "https://hermes.test")
	t.Setenv("HERMES_MAIL_SMTP_HOST", "smtp.test")
	t.Setenv("HERMES_MAIL_SMTP_PORT", "587")
	t.Setenv("HERMES_MAIL_SMTP_FROM", "Hermes <no-reply@hermes.test>")
	t.Setenv("HERMES_MAIL_SMTP_ENCRYPTION", "starttls")
	t.Setenv("HERMES_CRYPTO_ACTIVE_KEY", "k1")
	t.Setenv("HERMES_CRYPTO_MASTER_KEYS_K1", testMasterKey)
	root := NewRootCmd()
	cfg, err := loadConfig(root)
	require.NoError(t, err)
	assert.Equal(t, "sqlite", cfg.Database.Driver)
	assert.Equal(t, "env.db", filepath.Base(cfg.Database.DSN))
	assert.Equal(t, testJWTSecret, cfg.Auth.JWTSecret)
	assert.Equal(t, map[string]string{"k1": testMasterKey}, cfg.Crypto.MasterKeys)
}

// 校验失败时错误与日志都不得出现密钥值：错误会原样进 stderr 与日志。
func TestServe_InvalidConfig_NamesKeyWithoutLeakingSecret(t *testing.T) {
	dir := t.TempDir()
	shortSecret := strings.Repeat("s", 8)
	// 完整合法配置里只把 JWT 密钥换成过短的值，保证只命中这一条校验。
	path := writeTempConfig(t, dir)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	body := strings.Replace(string(raw),
		"jwt_secret: \""+testJWTSecret+"\"", "jwt_secret: \""+shortSecret+"\"", 1)
	require.NotEqual(t, string(raw), body, "应当命中密钥行完成替换")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
	defer slog.SetDefault(prev)

	root := NewRootCmd()
	root.SetArgs([]string{"serve", "--config", path})
	err = root.Execute()
	require.Error(t, err, "过短的 jwt_secret 必须让 serve 拒绝启动")
	assert.Contains(t, err.Error(), "auth.jwt_secret", "错误信息应指明配置键")
	assert.NotContains(t, err.Error(), shortSecret, "错误信息不得泄露密钥值")
	assert.NotContains(t, logBuf.String(), shortSecret, "日志不得泄露密钥值")
}
