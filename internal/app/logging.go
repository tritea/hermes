// 日志装配：log/slog JSON（或 text），级别来自配置。
// 访问日志带 request_id；不记录 Token、口令、hook 载荷和解密后的内容。
package app

import (
	"fmt"
	"io"
	"log/slog"
	"os"
)

// NewLogger 按配置构造 slog。level 取 debug|info|warn|error，
// format 取 json|text。
func NewLogger(level, format string) (*slog.Logger, error) {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(level)); err != nil {
		return nil, fmt.Errorf("log.level 取值 %q 不合法，必须是 debug、info、warn 或 error", level)
	}
	opts := &slog.HandlerOptions{Level: lvl}
	return newHandler(format, os.Stderr, opts)
}

// newHandler 拆出来便于测试注入写出目标。
func newHandler(format string, w io.Writer, opts *slog.HandlerOptions) (*slog.Logger, error) {
	switch format {
	case "json", "":
		return slog.New(slog.NewJSONHandler(w, opts)), nil
	case "text":
		return slog.New(slog.NewTextHandler(w, opts)), nil
	default:
		return nil, fmt.Errorf("log.format 取值 %q 不合法，必须是 json 或 text", format)
	}
}
