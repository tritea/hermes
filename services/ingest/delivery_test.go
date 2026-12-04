// 票 10 的送达路径用例：本地提交提示词带上排队指令（system-design 3.4）。
// 逐字段验证回应形态、送达记录与入口记录 ID 的对应关系。
package ingest_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// instructionFramingHead 用探针正文取固定说明（model 的纯函数）。
func instructionFramingHead(t *testing.T) string {
	t.Helper()
	framed, taken := model.FrameInstructionDelivery([]string{"探针"})
	require.Equal(t, 1, taken)
	return framed[:len(framed)-len("探针")]
}

// TestIngestDeliversQueuedInstruction 入队 → 提交 → additionalContext 含
// 固定说明与正文 → 指令转 delivered 并记录送达事件（验收清单第 1 条）。
func TestIngestDeliversQueuedInstruction(t *testing.T) {
	h := startFull(t)

	// 没有指令时立即回空回应（多次，确认无指令不拖慢）。
	for range 3 {
		out, _ := h.submit(t, "sess-10")
		assert.Equal(t, "{}", out)
	}

	// 入队一条 instruction，再提交：回应带 additionalContext。
	row := h.enqueue(t, "sess-10", "把回归测试补上")
	out, rec := h.submit(t, "sess-10")
	assert.Contains(t, out, "hookSpecificOutput")
	assert.Contains(t, out, `"hookEventName":"UserPromptSubmit"`)
	assert.Contains(t, out, "additionalContext")
	assert.Contains(t, out, "把回归测试补上")
	assert.Contains(t, out, strings.TrimSuffix(instructionFramingHead(t), "\n"),
		"服务端加的固定说明在回应里（换行在 JSON 里是 \\n）")
	assert.NotContains(t, out, "decision", "附带指令不携带决策字段（ADR-0004）")

	// 送达记录：delivered、via=prompt_submit、delivered_event_id=入口记录 ID。
	got := h.deliveredInstruction(t, "sess-10")
	assert.Equal(t, row.ID, got.ID)
	assert.Equal(t, model.InstructionStatusDelivered, got.Status)
	assert.Equal(t, model.InstructionDeliveredViaPromptSubmit, got.DeliveredVia)
	assert.Equal(t, rec.ID, got.DeliveredEventID, "送达记录显示是哪次事件带走的")
	require.NotNil(t, got.DeliveredAt)
	assert.True(t, got.DeliveredAt.Equal(h.Clock.Now()))

	// 入口记录是 passed：立即放行（api.md 第 4 节）。
	assert.Equal(t, model.HookOutcomePassed, rec.Outcome)

	// 已送达的不再送达：下一次提交回空回应。
	out, _ = h.submit(t, "sess-10")
	assert.Equal(t, "{}", out)
}

// TestIngestDeliversMultipleFIFO 多条指令按序合并：合并文本按创建顺序，
// 一次全带走；每条都记同一送达事件。
func TestIngestDeliversMultipleFIFO(t *testing.T) {
	h := startFull(t)
	h.submit(t, "sess-10")
	first := h.enqueue(t, "sess-10", "先跑测试")
	second := h.enqueue(t, "sess-10", "再补文档")

	out, rec := h.submit(t, "sess-10")
	assert.Contains(t, out, "先跑测试")
	assert.Contains(t, out, "再补文档")
	assert.Less(t, strings.Index(out, "先跑测试"), strings.Index(out, "再补文档"), "按创建顺序合并")

	var firstRow, secondRow model.Instruction
	require.NoError(t, h.DB.Where("id = ?", first.ID).First(&firstRow).Error)
	require.NoError(t, h.DB.Where("id = ?", second.ID).First(&secondRow).Error)
	assert.Equal(t, model.InstructionStatusDelivered, firstRow.Status)
	assert.Equal(t, model.InstructionStatusDelivered, secondRow.Status)
	assert.Equal(t, rec.ID, firstRow.DeliveredEventID)
	assert.Equal(t, rec.ID, secondRow.DeliveredEventID)
}

// TestIngestDeliveryCapOverflow 超过合并上限的留到下次：放不下的仍是
// queued，下一次提交带走（验收清单第 4 条）。
func TestIngestDeliveryCapOverflow(t *testing.T) {
	h := startFull(t)
	h.submit(t, "sess-10")
	chunk := strings.Repeat("字", 4000)
	_ = h.enqueue(t, "sess-10", chunk)
	_ = h.enqueue(t, "sess-10", chunk)
	overflow := h.enqueue(t, "sess-10", chunk+"（放不下的收尾）")

	out, _ := h.submit(t, "sess-10")
	assert.NotContains(t, out, "放不下的收尾", "放不下的不进合并文本")
	assert.Equal(t, 1, h.queuedInstructions(t, "sess-10"), "放不下的一条留在队列里")

	// 下一次提交把剩下的带走。
	out, _ = h.submit(t, "sess-10")
	assert.Contains(t, out, "放不下的收尾")
	assert.Equal(t, 0, h.queuedInstructions(t, "sess-10"))
	_ = overflow
}
