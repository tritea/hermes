// 边界分支的单元用例：不经过 testkit，直接注入失败的就绪实现与空前端。
package http_test

import (
	"context"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/clock"
	httptransport "git.podcode.net/podcode/hermes/transports/http"
)

// failingReadiness 模拟数据库不可达或迁移未应用。
type failingReadiness struct{}

func (failingReadiness) Ready(context.Context) error { return assert.AnError }

func newTestRouter(t *testing.T, ready httptransport.Readiness, spa fs.FS) *httptest.Server {
	t.Helper()
	r, err := httptransport.NewRouter(httptransport.Deps{
		Log:       slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Clock:     clock.NewSystem(),
		SPA:       spa,
		Readiness: ready,
	})
	require.NoError(t, err)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv
}

func TestReadyz_WhenNotReady_Returns503(t *testing.T) {
	srv := newTestRouter(t, failingReadiness{}, frontendFS())
	resp, err := srv.Client().Get(srv.URL + "/readyz")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	var body map[string]string
	require.NoError(t, jsonDecode(resp.Body, &body))
	assert.Equal(t, "unavailable", body["status"])
}

func TestSPA_WhenFrontendNotBuilt_Returns503(t *testing.T) {
	srv := newTestRouter(t, okReadiness{}, fstest.MapFS{}) // 空的嵌入目录
	resp, err := srv.Client().Get(srv.URL + "/")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	var env struct {
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	require.NoError(t, jsonDecode(resp.Body, &env))
	require.NotNil(t, env.Error)
	assert.Equal(t, "internal", env.Error.Code)
}

func TestNewRouter_WithoutLogger_UsesDefault(t *testing.T) {
	r, err := httptransport.NewRouter(httptransport.Deps{
		Clock:     clock.NewSystem(),
		SPA:       frontendFS(),
		Readiness: okReadiness{},
	})
	require.NoError(t, err)
	require.NotNil(t, r)
}

// okReadiness 恒为就绪。
type okReadiness struct{}

func (okReadiness) Ready(context.Context) error { return nil }
