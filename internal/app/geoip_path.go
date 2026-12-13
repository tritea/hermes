package app

import (
	"os"
	"path/filepath"
	"strings"
)

// defaultGeoIPDBPaths 是 auth.region_guard.geoip_db 留空时按顺序尝试的
// 默认路径（票 30）：优先用镜像内置的固定位置（Dockerfile 里 ADD 进来），
// 找不到再退回相对进程工作目录的 data/（非 Docker 的本地部署习惯）。
// 都不存在时返回空串，调用方按“未配置”安全降级。
func defaultGeoIPDBPaths() []string {
	return []string{"/app/ip2region_v4.xdb", filepath.Join("data", "ip2region_v4.xdb")}
}

// resolveGeoIPDBPath 决定地区库实际使用的路径（票 30）。
//   - 显式配置了 geoip_db：原样返回；文件缺失时由 geoip.NewResolver 构造
//     失败，走既有的安全降级（与票 25/26 的“绝不把用户锁在门外”一致）。
//   - 未配置：按 candidates 顺序返回第一个存在的普通文件；都不存在返回
//     空串，调用方按“未配置”安全降级。
//
// candidates 由调用方注入：单测用临时目录替代 /app，不依赖构建机上也存在
// 那个路径。
func resolveGeoIPDBPath(configured string, candidates []string) string {
	if strings.TrimSpace(configured) != "" {
		return configured
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}
