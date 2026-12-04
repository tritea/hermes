package turns_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	servicesturns "git.podcode.net/podcode/hermes/services/turns"
)

// TestHandleStopDecisionTree §3.3 决策树的表驱动矩阵：stop_hook_active ×
// 指令队列 × 在电脑前 × 后台任务。期望回应、入口 outcome、会话状态、
// 追问窗口与提醒一行锁死一个分支。
func TestHandleStopDecisionTree(t *testing.T) {
	away := 600 * time.Second // 10 分钟前提交过提示词：超出 presence 300 秒
	present := 30 * time.Second

	cases := []struct {
		name           string
		stopHookActive bool
		queued         []string
		promptAge      *time.Duration // nil = 没有本地活动记录
		background     string         // background_tasks 的原始 JSON
		crons          string         // session_crons 的原始 JSON
		wantHold       bool           // 这次调用是否被追问窗口挂起
		wantKind       model.HookResponseKind
		wantOutcome    string
		wantState      string
		wantFollowup   bool // 是否开了追问窗口
		wantNotice     bool
	}{
		{
			name:           "续做后的结束_队列空_不开窗口不发提醒",
			stopHookActive: true,
			promptAge:      &away,
			wantKind:       model.HookResponseEmpty, wantOutcome: model.HookOutcomePassed,
			wantState: model.ClaudeSessionStateIdle,
		},
		{
			name:           "续做后的结束_队列有指令_仍然带上续做",
			stopHookActive: true,
			queued:         []string{"继续把文档补上"},
			promptAge:      &away,
			wantKind:       model.HookResponseBlock, wantOutcome: model.HookOutcomeHeld,
			wantState: model.ClaudeSessionStateRunning,
		},
		{
			name:      "队列有指令_在电脑前_带上续做不开窗口",
			queued:    []string{"跑一遍回归"},
			promptAge: &present,
			wantKind:  model.HookResponseBlock, wantOutcome: model.HookOutcomeHeld,
			wantState: model.ClaudeSessionStateRunning,
		},
		{
			name:      "队列有指令_不在电脑前_带上续做（队列先于在电脑前判断）",
			queued:    []string{"跑一遍回归"},
			promptAge: &away,
			wantKind:  model.HookResponseBlock, wantOutcome: model.HookOutcomeHeld,
			wantState: model.ClaudeSessionStateRunning,
		},
		{
			name:      "在电脑前_直接放行不发提醒",
			promptAge: &present,
			wantKind:  model.HookResponseEmpty, wantOutcome: model.HookOutcomePassed,
			wantState: model.ClaudeSessionStateIdle,
		},
		{
			name:       "后台任务未完_直接放行不发提醒",
			promptAge:  &away,
			background: `[{"id":"b1"}]`,
			wantKind:   model.HookResponseEmpty, wantOutcome: model.HookOutcomePassed,
			wantState: model.ClaudeSessionStateIdle,
		},
		{
			name:      "定时任务未完_直接放行不发提醒",
			promptAge: &away,
			crons:     `[{"id":"c1"}]`,
			wantKind:  model.HookResponseEmpty, wantOutcome: model.HookOutcomePassed,
			wantState: model.ClaudeSessionStateIdle,
		},
		{
			name:      "不在电脑前且后台空_创建提醒并开追问窗口",
			promptAge: &away,
			wantHold:  true,
			wantKind:  model.HookResponseEmpty, wantOutcome: model.HookOutcomeHeld,
			wantState: model.ClaudeSessionStateIdle, wantFollowup: true, wantNotice: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := start(t)
			base := h.Clock.Now()
			var promptedAt *time.Time
			if tc.promptAge != nil {
				at := base.Add(-*tc.promptAge)
				promptedAt = &at
			}
			sess := h.register(t, "sess-1", promptedAt)
			enqueued := map[string]string{} // 正文 → 指令 ID
			for _, body := range tc.queued {
				enqueued[body] = h.enqueue(t, sess.ID, body).ID
			}
			in := h.stopInput(sess, func(p *model.StopPayload) {
				p.StopHookActive = tc.stopHookActive
				p.BackgroundTasks = []byte(tc.background)
				p.SessionCrons = []byte(tc.crons)
			})

			var res servicesturns.StopResult
			if tc.wantHold {
				done := h.stopAsync(in)
				// 窗口先开出来（提醒行与 followup_until 落库），断言窗口值
				// 后推进假时钟把窗口耗完——注入时钟，不真的等（验收清单第 2 条）。
				require.Eventually(t, func() bool {
					row := h.sessionRow(t, sess.ID)
					return row.FollowupUntil != nil && row.State == model.ClaudeSessionStateRunning
				}, 2*time.Second, 5*time.Millisecond, "追问窗口必须开启")
				open := h.sessionRow(t, sess.ID)
				require.NotNil(t, open.FollowupUntil)
				assert.True(t, open.FollowupUntil.Equal(base.Add(60*time.Second)),
					"followup_until 是当前时间加追问窗口")
				res = drainHold(t, h, done)
				row := h.sessionRow(t, sess.ID)
				assert.Equal(t, model.ClaudeSessionStateIdle, row.State, "窗口耗完后落回 idle")
				assert.Nil(t, row.FollowupUntil, "窗口耗完后 followup_until 清空")
			} else {
				res = h.stop(t, in)
				row := h.sessionRow(t, sess.ID)
				assert.Equal(t, tc.wantState, row.State)
				if tc.wantFollowup {
					require.NotNil(t, row.FollowupUntil)
					assert.True(t, row.FollowupUntil.Equal(base.Add(60*time.Second)),
						"followup_until 是当前时间加追问窗口")
				} else {
					assert.Nil(t, row.FollowupUntil, "不开追问窗口")
				}
			}
			assert.Equal(t, tc.wantKind, res.Response.Kind)
			assert.Equal(t, tc.wantOutcome, res.Outcome)

			row := h.sessionRow(t, sess.ID)
			assert.Equal(t, tc.wantState, row.State)

			// 提醒只在不在电脑前的分支产生（验收清单第 1 条）。
			var notices int64
			require.NoError(t, h.DB.Model(&model.Notice{}).Where("user_id = ?", h.UserID).Count(&notices).Error)
			if tc.wantNotice {
				assert.Equal(t, int64(1), notices)
				notice := h.noticeRow(t)
				assert.Equal(t, model.NoticeKindTurnFinished, notice.Kind)
				assert.Equal(t, "第一轮完成", string(notice.Body), "提醒内容含最后一条回复")
				assert.Equal(t, "demo", notice.Title, "标题取项目名")
			} else {
				assert.Equal(t, int64(0), notices, "在电脑前或后台未完时不产生提醒")
			}

			// 认领记录：带走的指令记 via=turn_end 且指向这次入口记录。
			for body, id := range enqueued {
				got := h.instructionRow(t, id)
				assert.Equal(t, model.InstructionStatusDelivered, got.Status, body)
				assert.Equal(t, model.InstructionDeliveredViaTurnEnd, got.DeliveredVia)
				assert.Equal(t, in.HookEventID, got.DeliveredEventID)
			}
			assert.Equal(t, int64(0), h.queuedCount(t, sess.ID))
		})
	}
}
