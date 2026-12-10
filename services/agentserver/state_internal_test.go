// 一轮结束提醒的迁移判定（票 06，TDD）：只有 running/waiting→idle 才提醒。
// 包内白盒——这个判定是“重连重报不刷提醒”的唯一出处，必须有表驱动覆盖。
package agentserver

import (
	"testing"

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
