// 健康探针。路径不带 /api/v1 前缀（api.md 第 12 节）：
// /healthz 报进程存活；/readyz 报数据库可达且迁移是最新。
package http

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
)

// handleHealthz 恒为 200：进程活着就能应答。
//
// @Summary     存活探针
// @Description 进程存活。路径不带 /api/v1 前缀，回应不带包络（api.md 第 12 节）。
// @Tags        系统
// @Produce     json
// @Success     200 {object} http.HealthResponse
// @Router      /healthz [get]
func handleHealthz(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// handleReadyz 报告数据库可达且迁移是最新。
//
// @Summary     就绪探针
// @Description 数据库可达且迁移是最新时 200，否则 503。路径不带 /api/v1 前缀，回应不带包络（api.md 第 12 节）。
// @Tags        系统
// @Produce     json
// @Success     200 {object} http.HealthResponse
// @Failure     503 {object} http.HealthResponse
// @Router      /readyz [get]
func handleReadyz(log *slog.Logger, readiness Readiness) gin.HandlerFunc {
	return func(c *gin.Context) {
		if err := readiness.Ready(c.Request.Context()); err != nil {
			log.Warn("readyz check failed", "err", err)
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	}
}
