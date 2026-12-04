package http

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/pkg/httpx"
)

// DefaultMaxBodyBytes 是除 hook 接收接口以外所有接口的请求体上限
// （system-design 第 6 节：其它接口 64 KiB）。hook 的 256 KiB 随 hook 工单配置。
const DefaultMaxBodyBytes int64 = 64 << 10

// bodyLimit 限制请求体：带 Content-Length 的在进入处理器前就拒绝；
// 分块传输的在读取时触发，错误经 errors.As(*http.MaxBytesError) 识别。
func bodyLimit(n int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.ContentLength > n {
			httpx.Error(c, http.StatusRequestEntityTooLarge, "payload_too_large", "请求体过大")
			c.Abort()
			return
		}
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, n)
		}
		c.Next()
	}
}

// isBodyTooLarge 报告绑定错误是否由体积上限引起。
func isBodyTooLarge(err error) bool {
	var tooLarge *http.MaxBytesError
	return errors.As(err, &tooLarge)
}
