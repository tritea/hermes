// Swagger 文档界面：仅当配置 server.docs_enabled 打开时挂路由（默认关闭，
// 公开部署不暴露）。注解是文档的源：用 swag init 重新生成 docs 包。
package http

import (
	"github.com/gin-gonic/gin"
	swaggerfiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
)

// registerSwaggerRoutes 挂文档 UI。生成命令见 docs/README 注释与
// tech-doc：go run github.com/swaggo/swag/cmd/swag@v1.16.6 init -g main.go -o docs
func registerSwaggerRoutes(r *gin.Engine) {
	r.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerfiles.Handler))
}
