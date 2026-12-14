package geoip

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestVendoredIPDatabaseChecksum 钉住随仓库提交的 IP 归属地库（票 30）：
// etc/ip2region_v4.xdb 必须与旁边的 .sha256 记录一致——文件被无意替换或
// 损坏时在 CI 直接报错，而不是等运维发现地区判断不对。镜像构建（Dockerfile
// 的 COPY）与默认路径查找（internal/app 的 /app/ip2region_v4.xdb）都以这份
// 文件为准；升级时替换文件并同步 .sha256。
func TestVendoredIPDatabaseChecksum(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	// 本文件在 pkg/geoip/ 下：上两级回到仓库根，etc/ 与仓库根同级。
	root := filepath.Join(filepath.Dir(thisFile), "..", "..", "etc")

	raw, err := os.ReadFile(filepath.Join(root, "ip2region_v4.xdb.sha256"))
	require.NoError(t, err)
	want := string(raw[:64]) // 记录文件：一行 64 位 hex（可带文件名）

	data, err := os.ReadFile(filepath.Join(root, "ip2region_v4.xdb"))
	require.NoError(t, err, "随仓库提交的地区库缺失——构建镜像与默认路径查找都依赖它")
	sum := sha256.Sum256(data)
	require.Equal(t, want, hex.EncodeToString(sum[:]),
		"etc/ip2region_v4.xdb 与 .sha256 记录不一致：文件被替换或损坏，请同步更新记录或回退")
}
