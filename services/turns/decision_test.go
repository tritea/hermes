package turns_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	servicesturns "git.podcode.net/podcode/hermes/services/turns"
)

// TestHandleStopDecisionTree ADR-0007 的 Stop 分派矩阵：stop_hook_active ×
// 指令队列 × 值守开关。presence 启发式已废除——最近一次本地提交提示词
// 的远近不再影响任何分支。期望回应、入口 outcome、会话状态、挂起窗口、
// 提醒与出站行逐项锁死一个分支。
func TestHandleStopDecisionTree(t *testing.T) {
	away := 600 * time.Second
	present := 30 * time.Second

	cases := []struct {
		name           string
		stopHookActive bool
		queued         []string
		watch          bool
		promptAge      *time.Duration // nil = 没有本地活动记录
		background     string         // background_tasks 的原始 JSON
		wantHold       bool           // 这次调用是否被值守挂起
		wantKind       model.HookResponseKind
		wantOutcome    string
		wantState      string
		wantFollowup   bool
		wantNotice     bool
		wantOutbox     bool
		wantQueued     bool     // 指令是否原样留在队列（送达时机不匹配）
		promptOnly     []string // 只在下次提交提示词送达的指令
	}{
		{
			// ADR-0009：续做后的那次结束也是“触发”，队列空就照常挂起并提醒。
			name:           "续做后的结束_队列空_值守开_仍挂起并提醒",
			stopHookActive: true, watch: true, promptAge: &away,
			wantHold: true,
			wantKind: model.HookResponseEmpty, wantOutcome: model.HookOutcomeHeld,
			wantState: model.ClaudeSessionStateIdle, wantFollowup: true, wantNotice: true, wantOutbox: true,
		},
		{
			name:           "续做后的结束_队列空_值守关_直接放行",
			stopHookActive: true, watch: false, promptAge: &present,
			wantKind: model.HookResponseEmpty, wantOutcome: model.HookOutcomePassed,
			wantState: model.ClaudeSessionStateIdle,
		},
		{
			name:      "值守关_队列空_本地活动很近_直接放行（presence 不参与）",
			watch:     false,
			promptAge: &present,
			wantKind:  model.HookResponseEmpty, wantOutcome: model.HookOutcomePassed,
			wantState: model.ClaudeSessionStateIdle,
		},
		{
			name:      "值守关_队列空_无本地活动_直接放行",
			watch:     false,
			promptAge: &away,
			wantKind:  model.HookResponseEmpty, wantOutcome: model.HookOutcomePassed,
			wantState: model.ClaudeSessionStateIdle,
		},
		{
			// ADR-0008：带"下一轮结束"时机的指令在值守关闭时也续做。
			name:      "值守关_队列有下一轮结束指令_立即续做",
			queued:    []string{"跑一遍回归"},
			watch:     false,
			promptAge: &away,
			wantKind:  model.HookResponseBlock, wantOutcome: model.HookOutcomeHeld,
			wantState: model.ClaudeSessionStateRunning,
		},
		{
			// 只接受"下次提交提示词"的指令不在一轮结束时被带走。
			name:       "值守关_队列仅提交提示词指令_直接放行且留在队列",
			promptOnly: []string{"回来再看"},
			watch:      false,
			promptAge:  &away,
			wantKind:   model.HookResponseEmpty, wantOutcome: model.HookOutcomePassed,
			wantState: model.ClaudeSessionStateIdle, wantQueued: true,
		},
		{
			name:      "值守开_队列有指令_队列先于挂起判断",
			queued:    []string{"把文档补上"},
			watch:     true,
			promptAge: &present,
			wantKind:  model.HookResponseBlock, wantOutcome: model.HookOutcomeHeld,
			wantState: model.ClaudeSessionStateRunning,
		},
		{
			name:      "值守开_队列空_本地活动很近_仍然挂起（presence 不参与）",
			watch:     true,
			promptAge: &present,
			wantHold:  true,
			wantKind:  model.HookResponseEmpty, wantOutcome: model.HookOutcomeHeld,
			wantState: model.ClaudeSessionStateIdle, wantFollowup: true, wantNotice: true, wantOutbox: true,
		},
		{
			name:      "值守开_队列空_无本地活动_挂起并发提醒",
			watch:     true,
			promptAge: &away,
			wantHold:  true,
			wantKind:  model.HookResponseEmpty, wantOutcome: model.HookOutcomeHeld,
			wantState: model.ClaudeSessionStateIdle, wantFollowup: true, wantNotice: true, wantOutbox: true,
		},
		{
			name:       "值守开_后台任务未完_仍然挂起发提醒",
			watch:      true,
			promptAge:  &away,
			background: `[{"id":"b1"}]`,
			wantHold:   true,
			wantKind:   model.HookResponseEmpty, wantOutcome: model.HookOutcomeHeld,
			wantState: model.ClaudeSessionStateIdle, wantFollowup: true, wantNotice: true, wantOutbox: true,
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
			for _, body := range tc.promptOnly {
				enqueued[body] = h.enqueuePromptOnly(t, sess.ID, body).ID
			}
			in := h.stopInput(sess, func(p *model.StopPayload) {
				p.StopHookActive = tc.stopHookActive
				p.BackgroundTasks = []byte(tc.background)
			})
			in.Policy.WatchMode = tc.watch
			in.Policy.StopHoldSeconds = 60

			var res servicesturns.StopResult
			if tc.wantHold {
				done := h.stopAsync(in)
				// 挂起先落库（提醒行与 followup_until），断言窗口值后推进
				// 假时钟把挂起耗完——注入时钟，不真的等。
				require.Eventually(t, func() bool {
					row := h.sessionRow(t, sess.ID)
					return row.FollowupUntil != nil && row.State == model.ClaudeSessionStateRunning
				}, 2*time.Second, 5*time.Millisecond, "值守挂起必须开启")
				open := h.sessionRow(t, sess.ID)
				require.NotNil(t, open.FollowupUntil)
				assert.True(t, open.FollowupUntil.Equal(base.Add(60*time.Second)),
					"followup_until 是当前时间加 Token 策略的挂起时长")
				res = drainHold(t, h, done)
				row := h.sessionRow(t, sess.ID)
				assert.Equal(t, model.ClaudeSessionStateIdle, row.State, "挂起耗完后落回 idle")
				assert.Nil(t, row.FollowupUntil, "挂起耗完后 followup_until 清空")
			} else {
				res = h.stop(t, in)
				assert.Equal(t, tc.wantState, h.sessionRow(t, sess.ID).State)
				assert.Nil(t, h.sessionRow(t, sess.ID).FollowupUntil, "不挂起")
			}
			assert.Equal(t, tc.wantKind, res.Response.Kind)
			assert.Equal(t, tc.wantOutcome, res.Outcome)
			assert.Equal(t, tc.wantState, h.sessionRow(t, sess.ID).State)

			// 提醒只在值守开启且队列空的挂起分支产生。
			var notices int64
			require.NoError(t, h.DB.Model(&model.Notice{}).Where("user_id = ?", h.UserID).Count(&notices).Error)
			if tc.wantNotice {
				assert.Equal(t, int64(1), notices)
				notice := h.noticeRow(t)
				assert.Equal(t, model.NoticeKindTurnFinished, notice.Kind)
				assert.Equal(t, "第一轮完成", string(notice.Body), "提醒内容含最后一条回复")
				assert.Equal(t, "demo", notice.Title, "标题取项目名")
				if tc.wantHold {
					require.NotNil(t, notice.HoldEndedAt, "挂起到点后提醒标为等待已结束")
				}
			} else {
				assert.Equal(t, int64(0), notices, "值守关闭或队列分支不产生提醒")
			}

			// 出站通知行只在值守开启的挂起分支入队，not_before 是宽限结束。
			rows := h.outboxRows(t)
			if tc.wantOutbox {
				require.NotEmpty(t, rows)
				for _, row := range rows {
					assert.Equal(t, model.OutboxKindNoticeFinished, row.Kind)
					assert.True(t, row.NotBefore.Equal(base.Add(15*time.Second)),
						"通知在宽限 15 秒后发出")
				}
			} else {
				assert.Empty(t, rows, "值守关闭或队列分支不发通知")
			}

			// 认领记录：值守关闭不认领，指令留在队列；值守开启带走的指令记
			// via=turn_end 且指向这次入口记录。
			for body, id := range enqueued {
				got := h.instructionRow(t, id)
				if tc.wantQueued {
					assert.Equal(t, model.InstructionStatusQueued, got.Status, body)
					assert.Empty(t, got.DeliveredVia, body)
					assert.Empty(t, got.DeliveredEventID, body)
					continue
				}
				assert.Equal(t, model.InstructionStatusDelivered, got.Status, body)
				assert.Equal(t, model.InstructionDeliveredViaTurnEnd, got.DeliveredVia)
				assert.Equal(t, in.HookEventID, got.DeliveredEventID)
			}
			if tc.wantQueued {
				assert.Equal(t, int64(len(enqueued)), h.queuedCount(t, sess.ID))
			} else {
				assert.Equal(t, int64(0), h.queuedCount(t, sess.ID))
			}
		})
	}
}
