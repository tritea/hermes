// 单页应用服务：同源同端口。带 hash 的 assets/ 长缓存；
// index.html、sw.js、manifest 每次校验；客户端路由回退到 index.html。
package http

import (
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/pkg/httpx"
)

// SPA 返回静态文件处理器。fsys 由 fs.Sub(web.Dist, "dist") 得到。
// 未匹配的 API 路径不会走到这里（router.go 已先行回 JSON 404）。
func SPA(fsys fs.FS) gin.HandlerFunc {
	return func(c *gin.Context) {
		p := strings.TrimPrefix(c.Request.URL.Path, "/")
		if f, err := fsys.Open(p); err == nil {
			_ = f.Close() // 只探测存在性，关闭失败不影响响应
			ext := path.Ext(p)
			if ext != "" && ext != ".html" && ext != ".webmanifest" {
				// 带 hash 的 assets/ 长缓存
				c.Header("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				c.Header("Cache-Control", "no-cache")
			}
			http.FileServer(http.FS(fsys)).ServeHTTP(c.Writer, c.Request)
			return
		}
		// 客户端路由回退：任何未匹配的路径都回壳页面。
		c.Header("Cache-Control", "no-cache")
		index, err := fs.ReadFile(fsys, "index.html")
		if err != nil {
			// 前端未构建：embed 目录只有 .gitkeep。
			httpx.Error(c, http.StatusServiceUnavailable, "internal", "前端未构建")
			return
		}
		c.Data(http.StatusOK, "text/html; charset=utf-8", index)
	}
}
