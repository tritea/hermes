// EffectiveSessionState 的表驱动单测（票 06，spec 4.4）：四条校正规则
// 各有覆盖，外加规则间的次序（pending 压过 ended_at、waiting 降级只在
// 无 pending 时发生）与空指针边界。纯函数不看库，用例直接喂值。
package sessions_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"git.podcode.net/podcode/hermes/model"
	servicessessions "git.podcode.net/podcode/hermes/services/sessions"
)

// endedAtOf 造一个确定的结束时间点：表驱动用例各自持有，避免共享可变值。
func endedAtOf() *time.Time {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return &at
}

// TestEffectiveSessionState 四条规则与边界（票 06）。每例给“存值、
// ended_at、pending 计数”，断言校正后的读视图状态。
func TestEffectiveSessionState(t *testing.T) {
	ended := endedAtOf()

	cases := []struct {
		name    string
		state   string
		endedAt *time.Time
		pending int64
		want    string
	}{
		{
			name:    "有pending请求就是waiting_存值running也校正",
			state:   model.ClaudeSessionStateRunning,
			endedAt: nil,
			pending: 2,
			want:    model.ClaudeSessionStateWaiting,
		},
		{
			name:    "有pending请求就是waiting_存值idle也校正",
			state:   model.ClaudeSessionStateIdle,
			endedAt: nil,
			pending: 1,
			want:    model.ClaudeSessionStateWaiting,
		},
		{
			name:    "pending优先于ended_at_双条件并存时waiting",
			state:   model.ClaudeSessionStateRunning,
			endedAt: ended,
			pending: 1,
			want:    model.ClaudeSessionStateWaiting,
		},
		{
			name:    "ended_at非空就是ended_存值idle也校正",
			state:   model.ClaudeSessionStateIdle,
			endedAt: ended,
			pending: 0,
			want:    model.ClaudeSessionStateEnded,
		},
		{
			name:    "ended_at非空就是ended_存值running也校正",
			state:   model.ClaudeSessionStateRunning,
			endedAt: ended,
			pending: 0,
			want:    model.ClaudeSessionStateEnded,
		},
		{
			name:    "存waiting但已无pending就是running",
			state:   model.ClaudeSessionStateWaiting,
			endedAt: nil,
			pending: 0,
			want:    model.ClaudeSessionStateRunning,
		},
		{
			name:    "存waiting与事实一致时原样_returning",
			state:   model.ClaudeSessionStateWaiting,
			endedAt: nil,
			pending: 5,
			want:    model.ClaudeSessionStateWaiting,
		},
		{
			name:    "running无pending无结束照存值返回",
			state:   model.ClaudeSessionStateRunning,
			endedAt: nil,
			pending: 0,
			want:    model.ClaudeSessionStateRunning,
		},
		{
			name:    "idle无pending无结束照存值返回",
			state:   model.ClaudeSessionStateIdle,
			endedAt: nil,
			pending: 0,
			want:    model.ClaudeSessionStateIdle,
		},
		{
			name:    "ended存值无pending无结束照存值返回",
			state:   model.ClaudeSessionStateEnded,
			endedAt: nil,
			pending: 0,
			want:    model.ClaudeSessionStateEnded,
		},
		{
			name:    "存值ended且有ended_at仍ended",
			state:   model.ClaudeSessionStateEnded,
			endedAt: ended,
			pending: 0,
			want:    model.ClaudeSessionStateEnded,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := servicessessions.EffectiveSessionState(tc.state, tc.endedAt, tc.pending)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestEffectiveSessionState_NilEndedAt 空指针边界：ended_at 为 nil 不是
// “已结束”，等待解除规则与照存值规则都按无结束处理。
func TestEffectiveSessionState_NilEndedAt(t *testing.T) {
	assert.Equal(t, model.ClaudeSessionStateEnded,
		servicessessions.EffectiveSessionState(model.ClaudeSessionStateIdle, endedAtOf(), 0),
		"非 nil 的 ended_at 进入 ended")
	assert.Equal(t, model.ClaudeSessionStateIdle,
		servicessessions.EffectiveSessionState(model.ClaudeSessionStateIdle, nil, 0),
		"nil 的 ended_at 照存值返回")
}
