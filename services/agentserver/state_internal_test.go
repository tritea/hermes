// 一轮结束提醒的迁移判定（票 06，TDD）：只有 running/waiting→idle 才提醒。
// 包内白盒——这个判定是“重连重报不刷提醒”的唯一出处，必须有表驱动覆盖。
package agentserver

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"git.podcode.net/podcode/hermes/model"
)

func TestShouldNotifyTurnFinished(t *testing.T) {
	cases := []struct {
		name  string
		prior string
		next  string
		want  bool
	}{
		{"running→idle 一轮完成", model.ClaudeSessionStateRunning, model.ClaudeSessionStateIdle, true},
		{"waiting→idle 等待后完成", model.ClaudeSessionStateWaiting, model.ClaudeSessionStateIdle, true},
		{"idle→idle 重报", model.ClaudeSessionStateIdle, model.ClaudeSessionStateIdle, false},
		{"ended→idle 重连纠正离线标记", model.ClaudeSessionStateEnded, model.ClaudeSessionStateIdle, false},
		{"空 prior→idle（行状态未知）", "", model.ClaudeSessionStateIdle, false},
		{"running→running 不提醒", model.ClaudeSessionStateRunning, model.ClaudeSessionStateRunning, false},
		{"idle→running 不提醒", model.ClaudeSessionStateIdle, model.ClaudeSessionStateRunning, false},
		{"running→ended 不提醒", model.ClaudeSessionStateRunning, model.ClaudeSessionStateEnded, false},
		{"waiting→running 不提醒", model.ClaudeSessionStateWaiting, model.ClaudeSessionStateRunning, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, shouldNotifyTurnFinished(tc.prior, tc.next))
		})
	}
}

// TestShouldNotifyTurnFinish 一轮结束提醒的在场判定（票 14，TDD）：间隔
// （本轮结束 − 最后一条 user 消息）大于阈值才提醒；等于阈值按“在场”抑制
// （票面：> 提醒、≤ 抑制）；阈值 0（或负值的防御）全部提醒；间隔为负
// （user 消息时间戳来自代理时钟、晚于服务端时钟）按“刚刚发言”抑制。
// 纯函数，表驱动覆盖。用时长而不是整型分钟数：整型截断会把 10 分 01 秒
// 错判成 10 分，恰好压线时语义就反了。
func TestShouldNotifyTurnFinish(t *testing.T) {
	minute := time.Minute
	cases := []struct {
		name            string
		idle            time.Duration
		thresholdMinute int
		want            bool
	}{
		{"阈值 0：全部提醒（间隔 0）", 0, 0, true},
		{"阈值 0：全部提醒（间隔再长也提醒）", 30 * minute, 0, true},
		{"负值阈值防御：全部提醒", 0, -1, true},
		{"间隔小于阈值：在场抑制", 9 * minute, 10, false},
		{"间隔压线差一秒：在场抑制", 10*minute - time.Second, 10, false},
		{"间隔等于阈值：抑制（票面 ≤ 抑制）", 10 * minute, 10, false},
		{"间隔刚过阈值：提醒", 10*minute + time.Second, 10, true},
		{"间隔远超阈值：提醒", 2 * time.Hour, 10, true},
		{"间隔为负（代理时钟略超前）：按刚发言抑制", -30 * time.Second, 10, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, shouldNotifyTurnFinish(tc.idle, tc.thresholdMinute))
		})
	}
}
