// 通知策略判定（P2-03）：静默时段的时区与跨午夜、坏数据按不静默；
// 静音来源按 Token ID 命中。
package notify

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"git.podcode.net/podcode/hermes/model"
)

func settingsWithQuiet(start, end, tz string) *model.UserSettings {
	return &model.UserSettings{QuietStart: start, QuietEnd: end, QuietTZ: tz}
}

// TestQuietHoursActive 覆盖：窗口内/外、跨午夜、起止相同=关闭、
// 非法时刻/时区按不静默（宁可多发一条，不吞通知）。
func TestQuietHoursActive(t *testing.T) {
	// 2026-06-01 12:00 UTC = 20:00 Asia/Shanghai。
	utcNoon := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		start string
		end   string
		tz    string
		now   time.Time
		want  bool
	}{
		{"inside simple", "19:00", "21:00", "Asia/Shanghai", utcNoon, true},
		{"outside simple", "21:00", "23:00", "Asia/Shanghai", utcNoon, false},
		{"midnight crossing inside late", "23:00", "08:00", "Asia/Shanghai",
			time.Date(2026, 6, 1, 16, 0, 0, 0, time.UTC), true}, // 00:00 上海
		{"midnight crossing outside noon", "23:00", "08:00", "Asia/Shanghai", utcNoon, false},
		{"same start end is off", "20:00", "20:00", "Asia/Shanghai", utcNoon, false},
		{"empty is off", "", "", "Asia/Shanghai", utcNoon, false},
		{"bad clock fails open", "24:00", "08:00", "Asia/Shanghai", utcNoon, false},
		{"bad tz fails open", "19:00", "21:00", "Mars/Olympus", utcNoon, false},
		{"utc window differs from shanghai", "12:00", "13:00", "UTC", utcNoon, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := settingsWithQuiet(tc.start, tc.end, tc.tz)
			assert.Equal(t, tc.want, quietHoursActive(st, tc.now))
		})
	}
	assert.False(t, quietHoursActive(nil, utcNoon), "nil 设置按不静默")
}

// TestMutedSource 命中按 Token ID；空列表与空 ID 都不命中。
func TestMutedSource(t *testing.T) {
	st := &model.UserSettings{MutedTokenIDs: `["tok-1","tok-2"]`}
	assert.True(t, mutedSource(st, "tok-1"))
	assert.False(t, mutedSource(st, "tok-3"))
	assert.False(t, mutedSource(st, ""))
	assert.False(t, mutedSource(&model.UserSettings{}, "tok-1"))
	assert.False(t, mutedSource(nil, "tok-1"))
}
