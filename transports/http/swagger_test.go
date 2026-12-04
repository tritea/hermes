// 文档 UI 的门控用例：server.docs_enabled 打开才提供 /swagger。
package http_test

import (
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
)

func bodyOf(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return string(raw)
}

// TestSwaggerUI_GatedByConfig 文档 UI 默认关闭；配置打开后能取到界面与
// 生成的文档（api.md 形态经 swag 从注解生成）。
func TestSwaggerUI_GatedByConfig(t *testing.T) {
	// 默认配置（docs_enabled=false）：/swagger 落到前端回退，没有文档界面。
	k := testkit.New(t)
	resp, err := k.Client.Get(k.Base + "/swagger/index.html")
	require.NoError(t, err)
	assert.NotContains(t, bodyOf(t, resp), "swagger-ui-bundle.js", "默认部署不暴露文档界面")

	// 打开 docs_enabled：界面与 doc.json 都能取到。
	cfg := testkit.NewTestConfig(t)
	cfg.Server.DocsEnabled = true
	docs := testkit.New(t, testkit.Options{Cfg: cfg})
	resp, err = docs.Client.Get(docs.Base + "/swagger/index.html")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, bodyOf(t, resp), "swagger-ui-bundle.js")

	resp, err = docs.Client.Get(docs.Base + "/swagger/doc.json")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, bodyOf(t, resp), `"title": "Hermes API"`)
}
