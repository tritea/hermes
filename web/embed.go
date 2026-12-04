// Package web 嵌入前端构建产物。frontend 的 vite build 输出到 web/dist，
// 构建产物编进二进制，单副本即可运行。
package web

import (
	"embed"
	"io/fs"
)

// Dist 是前端构建产物。目录为空时（只有 .gitkeep）也能编译，
// 路由对未构建的前端回退到 503。
//
//go:embed all:dist
var Dist embed.FS

// Sub 返回 dist 子目录的文件系统，供路由当作单页应用根使用。
func Sub() (fs.FS, error) {
	return fs.Sub(Dist, "dist")
}
