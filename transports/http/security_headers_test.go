// 安全响应头的黑盒用例（票 16）：抽查 API、hook 与 SPA 回退三类路由，
// 每个响应都带全套安全头；CSP 不允许内联脚本。
package http_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
)

// TestSecurityHeaders_OnAllRoutes 三类路由都带头。
func TestSecurityHeaders_OnAllRoutes(t *testing.T) {
	k := testkit.New(t)
	paths := []string{
		"/healthz",                         // 健康探针（无 /api 前缀）
		"/api/v1/auth/login",               // API（405 之外的正常回应路径）
		"/api/v1/hooks/user-prompt-submit", // hook（401 路径）
		"/some/spa/route",                  // SPA 回退（index.html）
	}
	for _, path := range paths {
		resp, err := k.Client.Get(k.Base + path)
		require.NoError(t, err, path)
		defer resp.Body.Close()
		h := resp.Header
		assert.Equal(t, "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; manifest-src 'self'; worker-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'",
			h.Get("Content-Security-Policy"), path)
		assert.Equal(t, "nosniff", h.Get("X-Content-Type-Options"), path)
		assert.Equal(t, "DENY", h.Get("X-Frame-Options"), path)
		assert.Equal(t, "no-referrer", h.Get("Referrer-Policy"), path)
		assert.Equal(t, "camera=(), microphone=(), geolocation=()", h.Get("Permissions-Policy"), path)
		assert.Equal(t, "max-age=31536000", h.Get("Strict-Transport-Security"), path)
	}
}

// TestSecurityHeaders_CSPAllowsBlobImages 票 56：实时图片用
// URL.createObjectURL 交给 <img>，img-src 必须放行 blob:，否则浏览器
// 以 CSP 违规拒载（浏览器实测：破图 + console 报 img-src 违规）。
func TestSecurityHeaders_CSPAllowsBlobImages(t *testing.T) {
	k := testkit.New(t)
	resp, err := k.Client.Get(k.Base + "/readyz")
	require.NoError(t, err)
	defer resp.Body.Close()
	csp := resp.Header.Get("Content-Security-Policy")
	assert.Contains(t, csp, "img-src 'self' data: blob:")
	assert.Contains(t, csp, "connect-src 'self'")
}

// TestSecurityHeaders_CSPNoInlineScript CSP 的 script-src 不允许内联。
func TestSecurityHeaders_CSPNoInlineScript(t *testing.T) {
	k := testkit.New(t)
	resp, err := k.Client.Get(k.Base + "/readyz")
	require.NoError(t, err)
	defer resp.Body.Close()
	csp := resp.Header.Get("Content-Security-Policy")
	assert.Contains(t, csp, "script-src 'self'")
	assert.NotContains(t, csp, "script-src 'self' 'unsafe-inline'")
	assert.Contains(t, csp, "frame-ancestors 'none'")
}
