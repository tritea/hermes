package turns_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	noticerepo "git.podcode.net/podcode/hermes/repository/notice"
	servicesturns "git.podcode.net/podcode/hermes/services/turns"
)

// register 登记一个会话行（State=running），返回完整行。
func (h *harness) register(t *testing.T, sessionKey string, promptedAt *time.Time) model.ClaudeSession {
	t.Helper()
	now := h.Clock.Now()
	fresh := model.ClaudeSession{
		ID:                newTurnID(),
		UserID:            h.UserID,
		APITokenID:        "tok-1",
		SessionKey:        sessionKey,
		State:             model.ClaudeSessionStateRunning,
		LastLocalPromptAt: promptedAt,
		LastEventAt:       &now,
		FirstSeenAt:       now,
		CreatedAt:         now,
	}
	row, _, err := h.Sessions.UpsertClaudeSessionByKey(context.Background(), &fresh, model.ClaudeSessionPatch{
		CWD:               strPtr("/home/x/demo"),
		ProjectName:       strPtr("demo"),
		LastLocalPromptAt: promptedAt,
	})
	require.NoError(t, err)
	return *row
}

// strPtr 构造字符串指针。
func strPtr(s string) *string { return &s }

// enqueuePromptOnly 下一条只在"下次提交提示词"送达的指令（ADR-0008）。
func (h *harness) enqueuePromptOnly(t *testing.T, sessionID, body string) *model.Instruction {
	t.Helper()
	row, err := h.Instructions.CreateWithDelivery(context.Background(), h.UserID, sessionID, body, model.InstructionViaWeb, false, true)
	require.NoError(t, err)
	return row
}

// enqueue 经指令服务下一条指令（默认"下一轮结束"送达）。
func (h *harness) enqueue(t *testing.T, sessionID, body string) *model.Instruction {
	t.Helper()
	row, err := h.Instructions.CreateWithDelivery(context.Background(), h.UserID, sessionID, body, model.InstructionViaWeb, true, false)
	require.NoError(t, err)
	return row
}

// stopInput 构造一次 Stop 输入：载荷按用例字段覆盖。
func (h *harness) stopInput(sess model.ClaudeSession, mutate func(p *model.StopPayload)) servicesturns.StopInput {
	payload := model.StopPayload{
		SessionID:            sess.SessionKey,
		CWD:                  sess.CWD,
		LastAssistantMessage: "第一轮完成",
	}
	if mutate != nil {
		mutate(&payload)
	}
	return servicesturns.StopInput{
		UserID:      h.UserID,
		Session:     sess,
		Payload:     payload,
		HookEventID: newTurnID(),
		// 默认值守开启、挂起 60 秒：追问窗口用例要这条路径；关闭值守的
		// 用例在拿到输入后覆盖 Policy。
		Policy: model.APITokenPolicy{
			WatchMode:       true,
			StopHoldSeconds: 60,
			EventPolicy:     model.ResolveAPITokenEventPolicy(nil),
		},
	}
}

// stop 同步跑一次 HandleStop（放行分支的用例用）。
func (h *harness) stop(t *testing.T, in servicesturns.StopInput) servicesturns.StopResult {
	t.Helper()
	res, err := h.Svc.HandleStop(context.Background(), in)
	require.NoError(t, err)
	return res
}

// stopAsync 在后台跑 HandleStop（追问窗口分支的用例用）：调用被窗口
// 挂起，结果从通道里取。
func (h *harness) stopAsync(in servicesturns.StopInput) <-chan servicesturns.StopResult {
	done := make(chan servicesturns.StopResult, 1)
	go func() {
		res, err := h.Svc.HandleStop(context.Background(), in)
		if err == nil {
			done <- res
		}
	}()
	return done
}

// sessionRow 重读会话行（状态断言以库为准）。
func (h *harness) sessionRow(t *testing.T, sessionID string) model.ClaudeSession {
	t.Helper()
	var row model.ClaudeSession
	require.NoError(t, h.DB.Where("id = ?", sessionID).First(&row).Error)
	return row
}

// queuedCount 取一个会话仍是 queued 的指令数。
func (h *harness) queuedCount(t *testing.T, sessionID string) int64 {
	t.Helper()
	var count int64
	require.NoError(t, h.DB.Model(&model.Instruction{}).
		Where("claude_session_id = ? AND status = ?", sessionID, model.InstructionStatusQueued).
		Count(&count).Error)
	return count
}

// instructionRow 按 ID 取指令行：直接查库，断言送达记录（状态、via 与
// 事件 ID 都不是加密列）。
func (h *harness) instructionRow(t *testing.T, id string) model.Instruction {
	t.Helper()
	var got model.Instruction
	require.NoError(t, h.DB.Where("id = ?", id).First(&got).Error)
	return got
}

// noticeRow 取属主当前唯一的提醒行：经仓储读（body 是加密列，读回解密）。
func (h *harness) noticeRow(t *testing.T) model.Notice {
	t.Helper()
	var raw model.Notice
	require.NoError(t, h.DB.Where("user_id = ?", h.UserID).First(&raw).Error)
	store, err := noticerepo.NewStore(h.DB, newTestCodec(t))
	require.NoError(t, err)
	row, err := store.GetNoticeByID(context.Background(), h.UserID, raw.ID)
	require.NoError(t, err)
	return *row
}

// outboxRows 取属主的全部出站行（值守提醒的通知断言用）。
func (h *harness) outboxRows(t *testing.T) []model.NotificationOutbox {
	t.Helper()
	var rows []model.NotificationOutbox
	require.NoError(t, h.DB.Where("user_id = ?", h.UserID).Order("created_at ASC").Find(&rows).Error)
	return rows
}

// drainHold 推进假时钟直到窗口分支的调用返回：计时器注册晚于断言点，
// 小步推进并让出调度，确保注册之后才到期（60 秒窗口，40 步 × 2 秒足够）。
func drainHold(t *testing.T, h *harness, done <-chan servicesturns.StopResult) servicesturns.StopResult {
	t.Helper()
	for range 40 {
		select {
		case res := <-done:
			return res
		default:
		}
		time.Sleep(5 * time.Millisecond)
		h.Clock.Advance(2 * time.Second)
	}
	t.Fatal("追问窗口的调用在推进 80 秒后仍未返回")
	return servicesturns.StopResult{}
}
