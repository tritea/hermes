// 测试里默认使用安静的日志：写进 io.Discard 的 JSON handler。
// LogRecorder 是断言日志输出的缝（票 15 的日志卫生检查）。
package testkit

import (
	"bytes"
	"io"
	"log/slog"
	"sync"
)

// quietLogger 返回丢弃全部输出的 slog，避免测试输出被访问日志淹没。
func quietLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
}

// LogRecorder 把 slog 的 JSON 输出全部留在一个缓冲里，供用例断言
// “日志里没有 Token、口令、hook 载荷或解密后的内容”。
type LogRecorder struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// NewLogRecorder 返回记录型日志器：Logger 注入装配，Output 在断言里读。
func NewLogRecorder() *LogRecorder {
	return &LogRecorder{}
}

// Logger 返回收集全部级别输出的 slog。
func (r *LogRecorder) Logger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(&lockedWriter{r: r}, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// Output 返回到目前为止的全部日志文本（并发安全）。
func (r *LogRecorder) Output() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.String()
}

// lockedWriter 把并发写串起来（slog 的 handler 串行写，保险起见再锁一层）。
type lockedWriter struct {
	r *LogRecorder
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.r.mu.Lock()
	defer w.r.mu.Unlock()
	return w.r.buf.Write(p)
}

var _ io.Writer = (*lockedWriter)(nil)
