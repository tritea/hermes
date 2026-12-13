// 每用户限流（票 23 C0）：建远程会话/续开/发消息三类入口按 userID 共享一个
// 令牌桶（pkg/ratelimit），超限回 429 rate_limited 与 meta.retry_after。
// 停止全部、打断、停止单会话是安全操作，不受限流约束（急停永远可达）。
package http

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	"git.podcode.net/podcode/hermes/pkg/ratelimit"
)

// agentRateLimit 构造按用户键控的限流中间件；limiter 为 nil 时直接放行
// （未配置 = 关闭，测试装配缺省关闭）。
func agentRateLimit(l *ratelimit.Limiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		if l == nil {
			c.Next()
			return
		}
		ok, retryAfter := l.Allow("user:" + userIDOf(c))
		if !ok {
			httpx.ErrorWithMeta(c, http.StatusTooManyRequests, model.CodeRateLimited,
				"操作太频繁，请稍后再试", httpx.Meta{"retry_after": int(retryAfter.Seconds())})
			c.Abort()
			return
		}
		c.Next()
	}
}

// agentRateLimitOf 取装配的每用户限流器（nil 安全）。
func agentRateLimitOf(deps Deps) *ratelimit.Limiter {
	return deps.AgentRateLimit
}
