package httpx_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/httpx"
)

func setup(t *testing.T, fn func(c *gin.Context)) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/x", fn)
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestOK_WritesEnvelope(t *testing.T) {
	w := setup(t, func(c *gin.Context) { httpx.OK(c, http.StatusOK, gin.H{"hello": "world"}) })
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/json; charset=utf-8", w.Header().Get("Content-Type"))
	var env httpx.Envelope
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.True(t, env.Success)
	assert.Nil(t, env.Error)
	assert.Nil(t, env.Meta)
	data, ok := env.Data.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "world", data["hello"])
}

func TestError_WritesEnvelopeWithCodeAndMessage(t *testing.T) {
	w := setup(t, func(c *gin.Context) { httpx.Error(c, http.StatusNotFound, "not_found", "资源不存在") })
	require.Equal(t, http.StatusNotFound, w.Code)
	var env httpx.Envelope
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.False(t, env.Success)
	assert.Nil(t, env.Data)
	require.NotNil(t, env.Error)
	assert.Equal(t, "not_found", env.Error.Code)
	assert.Equal(t, "资源不存在", env.Error.Message)
}

func TestErrorWithMeta_CarriesRetryAfter(t *testing.T) {
	w := setup(t, func(c *gin.Context) {
		httpx.ErrorWithMeta(c, http.StatusTooManyRequests, "rate_limited", "触发频率限制", httpx.Meta{"retry_after": 42})
	})
	var env httpx.Envelope
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.NotNil(t, env.Meta)
	assert.Equal(t, float64(42), (*env.Meta)["retry_after"])
}

func TestAbortError_StopsHandlerChain(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	reached := false
	r.GET("/x", func(c *gin.Context) { httpx.AbortError(c, http.StatusUnauthorized, "unauthorized", "没有凭证") }, func(*gin.Context) { reached = true })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
	require.Equal(t, http.StatusUnauthorized, w.Code)
	assert.False(t, reached, "Abort 之后不得继续执行后续处理器")
}

func TestErrorWithDetails_CarriesFieldIssues(t *testing.T) {
	w := setup(t, func(c *gin.Context) {
		httpx.ErrorWithDetails(c, http.StatusBadRequest, "validation_failed", "请求参数不合法",
			[]httpx.FieldError{{Field: "password", Rule: "min"}, {Field: "email", Rule: "email"}})
	})
	require.Equal(t, http.StatusBadRequest, w.Code)
	var env struct {
		Success bool `json:"success"`
		Error   *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Details []struct {
				Field string `json:"field"`
				Rule  string `json:"rule"`
			} `json:"details"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.NotNil(t, env.Error)
	assert.Equal(t, "validation_failed", env.Error.Code)
	require.Len(t, env.Error.Details, 2)
	assert.Equal(t, "password", env.Error.Details[0].Field)
	assert.Equal(t, "min", env.Error.Details[0].Rule)
}
