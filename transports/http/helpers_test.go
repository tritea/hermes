// http_test 包共用的小工具。
package http_test

import (
	"encoding/json"
	"io"
	"testing/fstest"
)

// frontendFS 是一个最小的前端产物：只有壳页面，足够覆盖回退路径。
func frontendFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("<!doctype html><html><body><div id=\"app\"></div></body></html>")},
	}
}

func jsonDecode(r io.Reader, v any) error {
	return json.NewDecoder(r).Decode(v)
}
