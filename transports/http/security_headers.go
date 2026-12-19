// 安全响应头（tech-patterns 4.1、票 16）：每个响应都带。CSP 不允许
// 内联脚本（票 08 的 SPA 构建产物没有内联脚本），connect-src 限定同源；
// style-src 的 'unsafe-inline' 只为 Vant 与 Vue 的 :style 绑定。
package http

import "github.com/gin-gonic/gin"

// contentSecurityPolicy 是静态站点的严格 CSP。font-src 含 data:
// 是因为 Vant 的图标字体以内联 data URI 打进构建产物（无独立字体文件）；
// img-src 同理已放行 data:。票 56 起 img-src 还放行 blob:——实时图片
// 只放在网页内存里（ADR-0015），页面用 URL.createObjectURL 把取到的
// blob 交给 <img> 显示；不放行 blob: 的话浏览器会以 CSP 违规拒载，图片
// 气泡只剩破图。blob: 只在页面自己的内存里产生，不扩大可加载的外部来源。
const contentSecurityPolicy = "default-src 'self'; " +
	"script-src 'self'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; " +
	"font-src 'self' data:; " +
	"connect-src 'self'; " +
	"manifest-src 'self'; " +
	"worker-src 'self'; " +
	"frame-ancestors 'none'; " +
	"base-uri 'self'; " +
	"form-action 'self'"

// securityHeaders 给每个响应写安全头：CSP、类型嗅探、引用器、框架、
// 权限与 HSTS（API 也带 HSTS：同一域名的页面走 HTTPS，头多余但无害）。
func securityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Strict-Transport-Security", "max-age=31536000")
		c.Next()
	}
}
