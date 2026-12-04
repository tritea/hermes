// 黑盒用例：通过 internal/testkit 从命令行入口同一份装配一路打到健康检查。
package http_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
)

// runHealthSuite 是健康检查的共用用例体，SQLite 与 PostgreSQL 各跑一遍。
func runHealthSuite(t *testing.T) {
	k := testkit.New(t)

	// healthz：进程存活，恒为 200。
	resp, err := k.Client.Get(k.Base + "/healthz")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.NotEmpty(t, resp.Header.Get("X-Request-ID"), "访问日志中间件应发回请求 ID")
	var body map[string]string
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	assert.Equal(t, "ok", body["status"])

	// readyz：迁移已应用到最新，应 200。
	ready, err := k.Client.Get(k.Base + "/readyz")
	require.NoError(t, err)
	defer ready.Body.Close()
	require.Equal(t, http.StatusOK, ready.StatusCode)
}

func TestHealthChecks_OnSQLite(t *testing.T) {
	runHealthSuite(t)
}

func TestHealthChecks_OnPostgres(t *testing.T) {
	if os.Getenv("HERMES_TEST_PG_DSN") == "" {
		t.Skip("HERMES_TEST_PG_DSN 未设置：跳过 PostgreSQL 黑盒用例")
	}
	runHealthSuite(t)
}

func TestUnmatchedAPIPath_ReturnsJSON404(t *testing.T) {
	k := testkit.New(t)
	resp, err := k.Client.Get(k.Base + "/api/v1/nope")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	require.Contains(t, resp.Header.Get("Content-Type"), "application/json", "API 未匹配路径必须回 JSON")

	var env struct {
		Success bool `json:"success"`
		Error   *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&env))
	assert.False(t, env.Success)
	require.NotNil(t, env.Error)
	assert.Equal(t, "not_found", env.Error.Code)
	assert.NotEmpty(t, env.Error.Message)
}

func TestRootPath_ServesSPABuiltByVite(t *testing.T) {
	k := testkit.New(t)

	// 根路径返回构建产物里的 index.html。
	resp, err := k.Client.Get(k.Base + "/")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Content-Type"), "text/html")
	page, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Contains(t, string(page), `<div id="app">`)

	// 客户端路由回退：未知非 API 路径也回 index.html。
	resp2, err := k.Client.Get(k.Base + "/some/client/route")
	require.NoError(t, err)
	defer resp2.Body.Close()
	require.Equal(t, http.StatusOK, resp2.StatusCode)
	page2, err := io.ReadAll(resp2.Body)
	require.NoError(t, err)
	assert.Contains(t, string(page2), `<div id="app">`)
}
