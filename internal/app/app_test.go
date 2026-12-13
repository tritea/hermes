// app 的外部测试：经 testkit 走同一份生产装配，覆盖 Build/Close/Readiness。
package app_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/app"
	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/pkg/database"
)

func TestBuild_WiresRouterAndClosesCleanly(t *testing.T) {
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "app.db"))
	require.NoError(t, err)
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	a, err := app.Build(testkit.NewTestConfig(t), db, app.Deps{Log: log})
	require.NoError(t, err)
	require.NotNil(t, a.Router())
	require.NoError(t, a.Close())
	assert.NoError(t, a.Close(), "重复关闭连接池应当安全")
}

// TestBuild_StepUpDegradesWithoutSMTP 覆盖安全降级（票 26）：配置开启二次
// 验证但没有 SMTP、也没有注入发信渠道时，守卫必须关闭并打 WARN，不能把
// 用户锁在门外。
func TestBuild_StepUpDegradesWithoutSMTP(t *testing.T) {
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "app-stepup.db"))
	require.NoError(t, err)
	cfg := testkit.NewTestConfig(t)
	cfg.Auth.StepUp.Enabled = true
	cfg.Mail.SMTP.Host = "" // 没有可用 SMTP，且 deps.Mail 为 nil
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	a, err := app.Build(cfg, db, app.Deps{Log: log})
	require.NoError(t, err)
	t.Cleanup(func() { _ = a.Close() })
	assert.False(t, a.Services().Auth.StepUpEnabled(), "没有发信渠道时必须安全降级为关闭")
}

// TestBuild_RegionGuardDegradesWithoutGeoIP 覆盖异地登录的安全降级（票 25）：
// 配置开启守卫但既没注入解析器也没配置 geoip_db 时，守卫必须关闭并打
// WARN，不能把用户锁在门外。
func TestBuild_RegionGuardDegradesWithoutGeoIP(t *testing.T) {
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "app-region.db"))
	require.NoError(t, err)
	cfg := testkit.NewTestConfig(t)
	cfg.Auth.RegionGuard.Enabled = true
	cfg.Auth.RegionGuard.GeoIPDB = ""
	// 保留 SMTP 配置，确保降级原因是地区库而不是发信渠道。
	require.NotEmpty(t, cfg.Mail.SMTP.Host)
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	a, err := app.Build(cfg, db, app.Deps{Log: log})
	require.NoError(t, err)
	t.Cleanup(func() { _ = a.Close() })
	assert.False(t, a.Services().Auth.RegionGuardEnabled(), "没有地区库时必须安全降级为关闭")
}

func TestKit_BootsFullStackThroughProductionAssembly(t *testing.T) {
	k := testkit.New(t)
	resp, err := k.Client.Get(k.Base + "/healthz")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

// 未迁移的库上 readyz 必须拒绝；连接池关闭后同样拒绝。
// 顺带覆盖 Build 的空依赖默认分支。
func TestReadyz_RefusesUnmigratedOrClosedDatabase(t *testing.T) {
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "fresh.db"))
	require.NoError(t, err)
	a, err := app.Build(testkit.NewTestConfig(t), db, app.Deps{})
	require.NoError(t, err)
	srv := httptest.NewServer(a.Router())
	t.Cleanup(srv.Close)

	resp, err := srv.Client().Get(srv.URL + "/readyz")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode, "迁移未应用时 readyz 应拒绝")

	require.NoError(t, a.Close())
	resp2, err := srv.Client().Get(srv.URL + "/readyz")
	require.NoError(t, err)
	defer resp2.Body.Close()
	assert.Equal(t, http.StatusServiceUnavailable, resp2.StatusCode, "数据库不可达时 readyz 应拒绝")
}
