package instructions_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
	servicesinstructions "git.podcode.net/podcode/hermes/services/instructions"
)

// instructionHeadOf 用探针正文取固定说明：纯函数对单条指令的合并文本
// 就是固定说明加探针。
func instructionHeadOf(t *testing.T) string {
	t.Helper()
	framed, taken := model.FrameInstructionDelivery([]string{"探针"})
	require.Equal(t, 1, taken)
	return framed[:len(framed)-len("探针")]
}

// TestCreate 立即入队（本票的 create 只入队，api.md 第 8 节；追问窗口内的
// 立即送达是票 11 的）。
func TestCreate(t *testing.T) {
	h := start(t)

	row := h.create(t, "把回归测试补上")
	assert.Equal(t, model.InstructionStatusQueued, row.Status)
	assert.Equal(t, model.InstructionViaWeb, row.CreatedVia)
	assert.Equal(t, h.UserID, row.UserID)
	assert.Equal(t, h.SessionID, row.ClaudeSessionID)
	assert.Equal(t, "把回归测试补上", string(row.Body))
	assert.Equal(t, len([]rune("把回归测试补上")), row.BodyLen)
	assert.True(t, row.ExpiresAt.Equal(h.Clock.Now().Add(72*time.Hour)), "默认有效期 72 小时")

	// 事件流有一条 instruction.updated，载荷是指令对象（api.md 第 9 节）。
	events := h.instructionEvents(t, h.UserID)
	require.Len(t, events, 1)
	assert.Equal(t, row.ID, events[0].RefID)
	assert.Equal(t, "把回归测试补上", events[0].Payload["body"])
	assert.Equal(t, model.InstructionStatusQueued, events[0].Payload["status"])
	assert.NotContains(t, events[0].Payload, "expires_at", "载荷是指令对象视图，不带内部字段")
}

// TestCreateValidation 正文 9000 字符上限（api.md 第 8 节）与空正文。
func TestCreateValidation(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	_, err := h.Svc.CreateWithDelivery(ctx, h.UserID, h.SessionID,
		strings.Repeat("字", model.InstructionBodyMaxChars+1), model.InstructionViaWeb, true, false)
	require.Error(t, err)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 400, e.Status)
	assert.Equal(t, model.CodeValidationFailed, e.Code)
	require.Len(t, e.Details, 1)
	assert.Equal(t, "body", e.Details[0].Field)
	assert.Equal(t, "max", e.Details[0].Rule)

	_, err = h.Svc.CreateWithDelivery(ctx, h.UserID, h.SessionID, "  ", model.InstructionViaWeb, true, false)
	require.Error(t, err)
	require.ErrorAs(t, err, &e)
	require.Len(t, e.Details, 1)
	assert.Equal(t, "body", e.Details[0].Field)
	assert.Equal(t, "required", e.Details[0].Rule)
}

// TestCreateSessionOwnership 会话必须存在且属于当前用户：查不到与非属主
// 都按 404（api.md 第 2 节，不泄露是否存在）。
func TestCreateSessionOwnership(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	_, err := h.Svc.CreateWithDelivery(ctx, h.UserID, "missing-session", "x", model.InstructionViaWeb, true, false)
	requireError404(t, err)

	_, err = h.Svc.CreateWithDelivery(ctx, h.OtherID, h.SessionID, "x", model.InstructionViaWeb, true, false)
	requireError404(t, err, "非属主的会话按不存在处理")
}

// TestCreateExpiresAtFromSettings 有效期按属主设置（system-design 第 6 节：
// 1 到 720 小时），读不到设置按部署默认值兜底。
func TestCreateExpiresAtFromSettings(t *testing.T) {
	h := start(t)
	require.NoError(t, h.DB.Model(&model.UserSettings{}).
		Where("user_id = ?", h.UserID).
		Update("instruction_ttl_hours", 5).Error)

	row := h.create(t, "五小时有效")
	assert.True(t, row.ExpiresAt.Equal(h.Clock.Now().Add(5*time.Hour)))

	// 删掉设置行：按部署默认值 72 小时兜底。
	require.NoError(t, h.DB.Where("user_id = ?", h.UserID).Delete(&model.UserSettings{}).Error)
	row = h.create(t, "默认有效期")
	assert.True(t, row.ExpiresAt.Equal(h.Clock.Now().Add(72*time.Hour)))
}

// TestCreateDeliveredViaInbox 票 69 的立即送达建行：行跳过排队直接以已送达
// 插入（status=delivered、delivered_via=inbox、delivered_event_id 为空、
// on_stop=true、来源 web），同一事务恰发一条 instruction.updated 且载荷就是
// 已送达（气泡不先"排队中"再跳）；已送达的行不再被事件认领带走（
// queued ──▶ delivered(via=inbox) 不经过 ClaimForDelivery）；归属与正文校验
// 同 CreateWithDelivery。
func TestCreateDeliveredViaInbox(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	row, err := h.Svc.CreateDeliveredViaInbox(ctx, h.UserID, h.SessionID, "电脑上马上继续")
	require.NoError(t, err)
	assert.Equal(t, model.InstructionStatusDelivered, row.Status)
	assert.Equal(t, model.InstructionDeliveredViaInbox, row.DeliveredVia)
	require.NotNil(t, row.DeliveredAt)
	assert.True(t, row.DeliveredAt.Equal(h.Clock.Now()), "送达时机记收件箱路径的当下")
	assert.Empty(t, row.DeliveredEventID, "没有入口事件")
	assert.True(t, row.OnStop, "与插话的排队建行同形：on_stop=true")
	assert.False(t, row.OnPrompt)
	assert.Equal(t, model.InstructionViaWeb, row.CreatedVia)
	assert.Equal(t, h.UserID, row.UserID)
	assert.Equal(t, h.SessionID, row.ClaudeSessionID)
	assert.Equal(t, "电脑上马上继续", string(row.Body))

	// 事件流恰一条 instruction.updated，载荷状态就是已送达。
	events := h.instructionEvents(t, h.UserID)
	require.Len(t, events, 1)
	assert.Equal(t, row.ID, events[0].RefID)
	assert.Equal(t, model.InstructionStatusDelivered, events[0].Payload["status"])
	assert.Equal(t, model.InstructionDeliveredViaInbox, events[0].Payload["delivered_via"])

	// 之后的 Stop 认领带不走它：它不在排队，AcceptsDelivery 也不认 inbox。
	res, err := h.Svc.ClaimForDelivery(ctx, h.UserID, h.SessionID,
		model.InstructionDeliveredViaTurnEnd, "stop-evt-1")
	require.NoError(t, err)
	assert.Empty(t, res.Delivered, "已送达的指令不会被事件二次带走")

	// 归属与正文校验同 CreateWithDelivery：404 与 400。
	_, err = h.Svc.CreateDeliveredViaInbox(ctx, h.OtherID, h.SessionID, "x")
	requireError404(t, err, "非属主的会话按不存在处理")
	_, err = h.Svc.CreateDeliveredViaInbox(ctx, h.UserID, "missing-session", "x")
	requireError404(t, err)
	_, err = h.Svc.CreateDeliveredViaInbox(ctx, h.UserID, h.SessionID, "  ")
	require.Error(t, err)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 400, e.Status)
	assert.Equal(t, model.CodeValidationFailed, e.Code)
}

// TestList FIFO 与懒惰过期：读路径顺带把超过有效期的排队指令登记为 expired。
func TestList(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	first := h.create(t, "第一条")
	h.Clock.Advance(time.Minute) // 错开创建时间：过期时间随之错开
	second := h.create(t, "第二条")

	rows, err := h.Svc.List(ctx, h.UserID, h.SessionID)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, first.ID, rows[0].ID)
	assert.Equal(t, second.ID, rows[1].ID)

	// 推进到第一条已过期、第二条还在有效期的时刻：list 登记过期并如实返回。
	h.Clock.Advance(72*time.Hour - 30*time.Second)
	rows, err = h.Svc.List(ctx, h.UserID, h.SessionID)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, model.InstructionStatusExpired, rows[0].Status)
	assert.Equal(t, model.InstructionStatusQueued, rows[1].Status)

	// 非属主的会话按不存在处理。
	_, err = h.Svc.List(ctx, h.OtherID, h.SessionID)
	requireError404(t, err)
}

// TestCancelQueued 撤销排队指令：转 cancelled 并发事件；之后再提交不送达
// （验收清单：撤销排队指令后不再送达）。
func TestCancelQueued(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	row := h.create(t, "撤销我")

	got, err := h.Svc.Cancel(ctx, h.UserID, row.ID)
	require.NoError(t, err)
	assert.Equal(t, model.InstructionStatusCancelled, got.Status)

	// 事件流：创建与撤销各一条 instruction.updated，状态如实。
	events := h.instructionEvents(t, h.UserID)
	require.Len(t, events, 2)
	assert.Equal(t, model.InstructionStatusCancelled, events[1].Payload["status"])

	// 撤销之后的认领带不走它。
	res, err := h.Svc.ClaimForPromptSubmit(ctx, h.UserID, h.SessionID, "evt-1")
	require.NoError(t, err)
	assert.Empty(t, res.Delivered)
	assert.Equal(t, "", res.Context)
}

// TestCancelConflict 未知/非属主 404，非 queued 409 conflict（api.md 第 2 节）。
func TestCancelConflict(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	delivered := h.create(t, "已送达的")
	_, err := h.Svc.ClaimForPromptSubmit(ctx, h.UserID, h.SessionID, "evt-1")
	require.NoError(t, err)
	require.NoError(t, h.DB.Where("id = ?", delivered.ID).First(&delivered).Error)
	require.Equal(t, model.InstructionStatusDelivered, delivered.Status)

	_, err = h.Svc.Cancel(ctx, h.UserID, delivered.ID)
	require.ErrorIs(t, err, servicesinstructions.ErrNotCancellable,
		"已送达的指令撤销不了（服务层哨兵，传输层映射 409 conflict）")

	_, err = h.Svc.Cancel(ctx, h.UserID, "missing")
	requireError404(t, err)

	_, err = h.Svc.Cancel(ctx, h.OtherID, delivered.ID)
	requireError404(t, err, "非属主按不存在处理")
}

// TestClaimForPromptSubmit 提交提示词的送达：FIFO 合并、固定说明加正文、
// 带走即记录（delivered_via=prompt_submit 与入口记录 ID）。
func TestClaimForPromptSubmit(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	first := h.create(t, "先跑测试")
	second := h.create(t, "再补文档")

	res, err := h.Svc.ClaimForPromptSubmit(ctx, h.UserID, h.SessionID, "hook-evt-7")
	require.NoError(t, err)
	require.Len(t, res.Delivered, 2)
	assert.Equal(t, first.ID, res.Delivered[0].ID, "按创建顺序带走")
	assert.Equal(t, second.ID, res.Delivered[1].ID)
	assert.Contains(t, res.Context, "先跑测试")
	assert.Contains(t, res.Context, "再补文档")
	assert.Contains(t, res.Context, instructionHeadOf(t), "回应正文里有服务端加的固定说明")
	assert.LessOrEqual(t, len([]rune(res.Context)), model.InstructionDeliveryMaxChars)

	// 送达记录：via 与事件 ID 落到行上。
	for _, row := range res.Delivered {
		assert.Equal(t, model.InstructionStatusDelivered, row.Status)
		assert.Equal(t, model.InstructionDeliveredViaPromptSubmit, row.DeliveredVia)
		assert.Equal(t, "hook-evt-7", row.DeliveredEventID)
		require.NotNil(t, row.DeliveredAt)
	}

	// 事件流：送达也各发一条 instruction.updated。
	events := h.instructionEvents(t, h.UserID)
	require.Len(t, events, 4, "创建两条 + 送达两条")
	assert.Equal(t, model.InstructionStatusDelivered, events[3].Payload["status"])
}

// TestClaimCapOverflow 超过合并上限的留到下次：放不下的仍是 queued，
// 合并文本不超过 10000（system-design 第 6 节）。
func TestClaimCapOverflow(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	chunk := strings.Repeat("字", 4000)
	first := h.create(t, chunk)
	second := h.create(t, chunk)
	third := h.create(t, chunk+"（第三条的收尾）")

	res, err := h.Svc.ClaimForPromptSubmit(ctx, h.UserID, h.SessionID, "evt-1")
	require.NoError(t, err)
	require.Len(t, res.Delivered, 2, "第三条放不下，留到下次")
	assert.Equal(t, first.ID, res.Delivered[0].ID)
	assert.Equal(t, second.ID, res.Delivered[1].ID)
	assert.LessOrEqual(t, len([]rune(res.Context)), model.InstructionDeliveryMaxChars)
	assert.NotContains(t, res.Context, string(third.Body), "第三条不在合并文本里")

	// 下一次提交把剩下的带走。
	res, err = h.Svc.ClaimForPromptSubmit(ctx, h.UserID, h.SessionID, "evt-2")
	require.NoError(t, err)
	require.Len(t, res.Delivered, 1)
	assert.Equal(t, third.ID, res.Delivered[0].ID)
}

// TestClaimNothingQueued 没有排队指令时：空结果、无事件（api.md 第 4 节：
// 本地提交没有排队指令时立即回空回应，多次确认无指令不拖慢）。
func TestClaimNothingQueued(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	for range 3 {
		res, err := h.Svc.ClaimForPromptSubmit(ctx, h.UserID, h.SessionID, "evt-x")
		require.NoError(t, err)
		assert.Empty(t, res.Delivered)
		assert.Equal(t, "", res.Context)
	}
	assert.Empty(t, h.instructionEvents(t, h.UserID), "没有指令就没有事件")
}

// TestClaimLazyExpiry 超过有效期的排队指令在认领路径登记过期：带不走、
// 状态转 expired 并发事件；还在有效期的照常带走。
func TestClaimLazyExpiry(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	overdue := h.create(t, "已过期")
	require.NoError(t, h.DB.Model(&model.Instruction{}).
		Where("id = ?", overdue.ID).
		Update("expires_at", h.Clock.Now().Add(-time.Second)).Error)
	fresh := h.create(t, "还在有效期")

	res, err := h.Svc.ClaimForPromptSubmit(ctx, h.UserID, h.SessionID, "evt-1")
	require.NoError(t, err)
	require.Len(t, res.Delivered, 1)
	assert.Equal(t, fresh.ID, res.Delivered[0].ID)
	require.Len(t, res.Expired, 1)
	assert.Equal(t, overdue.ID, res.Expired[0].ID)
	assert.Equal(t, model.InstructionStatusExpired, res.Expired[0].Status)

	events := h.instructionEvents(t, h.UserID)
	require.Len(t, events, 4, "创建两条 + 送达一条 + 过期一条")
	assert.Equal(t, model.InstructionStatusDelivered, events[2].Payload["status"])
	assert.Equal(t, model.InstructionStatusExpired, events[3].Payload["status"])
}

// TestClaimNonOwnerSession 非属主的会话带不走任何指令（属主隔离）。
func TestClaimNonOwnerSession(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	h.create(t, "我的指令")

	res, err := h.Svc.ClaimForPromptSubmit(ctx, h.OtherID, h.SessionID, "evt-1")
	require.NoError(t, err)
	assert.Empty(t, res.Delivered)
	assert.Equal(t, "", res.Context)
}

// TestClaimTurnEndVia 认领途径是参数：票 11 的 Stop 送达复用同一原子认领
// （turn_end / followup），这里验证 via 如实落库。
func TestClaimTurnEndVia(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	row := h.create(t, "本轮结束带走")

	res, err := h.Svc.ClaimForDelivery(ctx, h.UserID, h.SessionID,
		model.InstructionDeliveredViaTurnEnd, "stop-evt-1")
	require.NoError(t, err)
	require.Len(t, res.Delivered, 1)
	assert.Equal(t, row.ID, res.Delivered[0].ID)
	assert.Equal(t, model.InstructionDeliveredViaTurnEnd, res.Delivered[0].DeliveredVia)
	assert.Equal(t, "stop-evt-1", res.Delivered[0].DeliveredEventID)
	assert.Contains(t, res.Context, "本轮结束带走")
}

// ---- 断言帮手 ----

func requireError404(t *testing.T, err error, msg ...string) {
	t.Helper()
	require.Error(t, err)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 404, e.Status, strings.Join(msg, " "))
	assert.Equal(t, model.CodeNotFound, e.Code, strings.Join(msg, " "))
}

func requireConflict(t *testing.T, err error, msg ...string) {
	t.Helper()
	require.Error(t, err)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 409, e.Status, strings.Join(msg, " "))
	assert.Equal(t, model.CodeConflict, e.Code, strings.Join(msg, " "))
}
