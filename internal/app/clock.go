package app

import (
	"log/slog"

	"git.podcode.net/podcode/hermes/pkg/clock"
)

// newSystemClock 返回真实时钟；装配默认值的共用小工具。
func newSystemClock() clock.Clock { return clock.NewSystem() }

// defaultLog 在装配参数缺省时给 slog.Default()。
func defaultLog(l *slog.Logger) *slog.Logger {
	if l == nil {
		return slog.Default()
	}
	return l
}
