package web

import (
	"io/fs"
	"testing"

	"github.com/stretchr/testify/require"
)

// 嵌入产物必须先由 frontend 的 npm run build 生成（tech-doc 2.2）。
func TestDist_EmbedsBuiltIndex(t *testing.T) {
	_, err := fs.ReadFile(Dist, "dist/index.html")
	require.NoError(t, err, "web/dist/index.html 缺失：先在 frontend 里执行 npm run build")
}

func TestSub_ExposesDistTree(t *testing.T) {
	fsys, err := Sub()
	require.NoError(t, err)
	_, err = fs.ReadFile(fsys, "index.html")
	require.NoError(t, err)
}
