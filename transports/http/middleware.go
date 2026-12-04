// 访问日志与请求 ID 中间件。日志用 slog JSON，每条带 request_id；
// 不记录请求体、查询串、Token、口令和任何解密后的内容。
package http

import (
	"log/slog"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const requestIDKey = "request_id"

// requestID 为每个请求生成 UUIDv7，放进 context 与响应头。
func requestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := uuid.NewV7()
		if err != nil {
			id = uuid.New() // 熵不足时退回 v4；不因此拒绝请求
		}
		value := id.String()
		c.Set(requestIDKey, value)
		c.Header("X-Request-ID", value)
		c.Next()
	}
}

// accessLog 在请求结束后写一条访问日志。
func accessLog(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		log.Info("http request",
			"request_id", requestIDOf(c),
			"method", c.Request.Method,
			"path", c.Request.URL.Path, // 只记路径，不记查询串
			"status", c.Writer.Status(),
			"latency_ms", time.Since(start).Milliseconds(),
			"bytes", c.Writer.Size(),
			"client_ip", c.ClientIP(),
		)
	}
}

// requestIDOf 取出请求 ID；中间件缺失时给占位符，日志不因此中断。
func requestIDOf(c *gin.Context) string {
	if v, ok := c.Get(requestIDKey); ok {
		if id, ok := v.(string); ok {
			return id
		}
	}
	return "-"
}
