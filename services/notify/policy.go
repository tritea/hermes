// policy.go：分发器的通知策略判定（票 P2-03）——静默时段与静音来源。
// 两者都只影响通知路由：请求照样等待、照样按时收尾，收件箱照常实时。
package notify

import (
	"strconv"
	"time"

	"git.podcode.net/podcode/hermes/model"
)

// defaultQuietTZ 是静默时区的兜底：设置行缺值时按 Asia/Shanghai
// （与迁移的列默认值一致）。
const defaultQuietTZ = "Asia/Shanghai"

// quietHoursActive 报告 now 是否落在用户的静默时段内：时刻按 quiet_tz
// 换算成用户本地时间，再做 HH:MM 区间比较。任一起止为空视为关闭；
// 起止相同也视为关闭（不把整天静默当成用户意图）；时区或时刻坏数据
// 按不静默处理（失败即退回：宁可多发一条，不吞掉通知）。
func quietHoursActive(st *model.UserSettings, now time.Time) bool {
	if st == nil || st.QuietStart == "" || st.QuietEnd == "" {
		return false
	}
	start, ok := clockMinutes(st.QuietStart)
	if !ok {
		return false
	}
	end, ok := clockMinutes(st.QuietEnd)
	if !ok || start == end {
		return false
	}
	tz := st.QuietTZ
	if tz == "" {
		tz = defaultQuietTZ
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return false
	}
	local := now.In(loc)
	current := local.Hour()*60 + local.Minute()
	if start < end {
		return current >= start && current < end
	}
	// 跨午夜：例如 23:00-07:00。
	return current >= start || current < end
}

// clockMinutes 把严格的 HH:MM（24 小时制）解析成当天的分钟数。
func clockMinutes(v string) (int, bool) {
	if len(v) != 5 || v[2] != ':' {
		return 0, false
	}
	hour, err := strconv.Atoi(v[:2])
	if err != nil || hour < 0 || hour > 23 {
		return 0, false
	}
	minute, err := strconv.Atoi(v[3:])
	if err != nil || minute < 0 || minute > 59 {
		return 0, false
	}
	return hour*60 + minute, true
}

// mutedSource 报告请求的上报 Token 是否在用户的静音来源列表里。
func mutedSource(st *model.UserSettings, tokenID string) bool {
	if st == nil || tokenID == "" {
		return false
	}
	for _, id := range st.MutedTokenIDList() {
		if id == tokenID {
			return true
		}
	}
	return false
}
