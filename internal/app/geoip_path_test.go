package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeGeoIPTempFile 在临时目录里造一个“地区库”文件；路径由用例决定，
// 不依赖构建机上真的存在 /app 或 data/。
func writeGeoIPTempFile(t *testing.T, path string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("xdb"), 0o600))
	return path
}

// TestResolveGeoIPDBPath 钉住票 30 的默认路径查找顺序：按候选列表取第一个
// 存在的文件、显式配置优先、都不存在时返回空串（调用方据此安全降级）。
func TestResolveGeoIPDBPath(t *testing.T) {
	t.Run("按顺序取第一个存在的候选", func(t *testing.T) {
		dir := t.TempDir()
		first := writeGeoIPTempFile(t, filepath.Join(dir, "app", "ip2region_v4.xdb"))
		second := writeGeoIPTempFile(t, filepath.Join(dir, "data", "ip2region_v4.xdb"))
		assert.Equal(t, first, resolveGeoIPDBPath("", []string{first, second}))
	})

	t.Run("第一个缺失时退回第二个", func(t *testing.T) {
		dir := t.TempDir()
		first := filepath.Join(dir, "app", "ip2region_v4.xdb") // 不创建
		second := writeGeoIPTempFile(t, filepath.Join(dir, "data", "ip2region_v4.xdb"))
		assert.Equal(t, second, resolveGeoIPDBPath("", []string{first, second}))
	})

	t.Run("都不存在时返回空串", func(t *testing.T) {
		dir := t.TempDir()
		first := filepath.Join(dir, "app", "ip2region_v4.xdb")
		second := filepath.Join(dir, "data", "ip2region_v4.xdb")
		assert.Empty(t, resolveGeoIPDBPath("", []string{first, second}))
	})

	t.Run("目录不算命中", func(t *testing.T) {
		dir := t.TempDir()
		dirCandidate := filepath.Join(dir, "app", "ip2region_v4.xdb")
		require.NoError(t, os.MkdirAll(dirCandidate, 0o700))
		second := writeGeoIPTempFile(t, filepath.Join(dir, "data", "ip2region_v4.xdb"))
		assert.Equal(t, second, resolveGeoIPDBPath("", []string{dirCandidate, second}))
	})

	t.Run("显式配置优先于候选且不检查存在性", func(t *testing.T) {
		dir := t.TempDir()
		candidate := writeGeoIPTempFile(t, filepath.Join(dir, "data", "ip2region_v4.xdb"))
		configured := filepath.Join(dir, "explicit", "missing.xdb") // 不创建
		assert.Equal(t, configured, resolveGeoIPDBPath(configured, []string{candidate}),
			"显式 geoip_db 原样使用，缺失交给 NewResolver 触发既有降级")
	})

	t.Run("没有候选时返回空串", func(t *testing.T) {
		assert.Empty(t, resolveGeoIPDBPath("", nil))
	})

	t.Run("默认候选顺序固定为 /app 再 data", func(t *testing.T) {
		assert.Equal(t, []string{"/app/ip2region_v4.xdb", filepath.Join("data", "ip2region_v4.xdb")},
			defaultGeoIPDBPaths())
	})
}
