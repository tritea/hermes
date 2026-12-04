// Access Token 鉴权中间件：受保护接口的统一入口。
package http

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/httpx"
)

// 上下文键：认证通过后写入，处理器从这里取属主与所属登录。
const (
	ctxUserID    = "auth_user_id"
	ctxSessionID = "auth_session_id"
	ctxUser      = "auth_user"
)

// apiTokenPrefix 是 API Token 的形态：只能上报 hook 事件（api.md 第 3 节）。
const apiTokenPrefix = "hermes_"

// bearerToken 取 Authorization 头里 Bearer 后面的凭证；形态不对返回空串。
func bearerToken(header string) string {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return ""
	}
	return strings.TrimSpace(header[len(prefix):])
}

// requireAuth 校验 Access Token：没有凭证回 401 unauthorized；用 API Token
// 访问非 hook 接口回 403 forbidden（api.md 第 3 节）；其余交给服务层校验
// 签名、所属登录与用户状态，不通过就 401。通过后把属主写进上下文。
func requireAuth(deps Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := bearerToken(c.Request.Header.Get("Authorization"))
		switch {
		case token == "":
			httpx.Error(c, http.StatusUnauthorized, model.CodeUnauthorized, "请先登录")
			c.Abort()
			return
		case strings.HasPrefix(token, apiTokenPrefix):
			httpx.Error(c, http.StatusForbidden, model.CodeForbidden, "API Token 只能上报 hook 事件")
			c.Abort()
			return
		}
		user, sessionID, err := deps.Auth.Authenticate(c.Request.Context(), token)
		if err != nil {
			writeServiceError(c, deps.Log, err)
			c.Abort()
			return
		}
		c.Set(ctxUserID, user.ID)
		c.Set(ctxSessionID, sessionID)
		c.Set(ctxUser, user)
		c.Next()
	}
}

// userIDOf 取上下文里的属主 ID；中间件缺失时返回空串，处理器不该走到这条路。
func userIDOf(c *gin.Context) string {
	if v, ok := c.Get(ctxUserID); ok {
		if id, ok := v.(string); ok {
			return id
		}
	}
	return ""
}

// sessionIDOf 取上下文里的登录 ID。
func sessionIDOf(c *gin.Context) string {
	if v, ok := c.Get(ctxSessionID); ok {
		if id, ok := v.(string); ok {
			return id
		}
	}
	return ""
}

// requestMeta 把客户地址与浏览器标识写进 context（pkg/contextx）：
// 传输层入口写入一次，服务层从 context 读取，不作为显式参数层层传。
func requestMeta() gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := contextx.WithUserAgent(contextx.WithIP(c.Request.Context(), c.ClientIP()), c.Request.UserAgent())
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}
