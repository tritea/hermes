package model

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestValidateInstructionBody 正文规则（system-design 第 6 节）：正文最多
// 9000 个字符（按 Unicode 字符数计），不能为空。
func TestValidateInstructionBody(t *testing.T) {
	assert.Empty(t, ValidateInstructionBody("把测试补上"))

	assert.Equal(t, []FieldIssue{{Field: "body", Rule: "required"}},
		ValidateInstructionBody(""), "空正文不合法")

	long := strings.Repeat("字", InstructionBodyMaxChars+1)
	assert.Equal(t, []FieldIssue{{Field: "body", Rule: "max"}},
		ValidateInstructionBody(long), "超长正文不合法")

	exact := strings.Repeat("字", InstructionBodyMaxChars)
	assert.Empty(t, ValidateInstructionBody(exact), "恰好 9000 个字符合法")

	// 按 rune 计：3000 个三字节汉字是 3000 个字符，不是 9000 字节的问题面。
	runes := strings.Repeat("指令", InstructionBodyMaxChars/2)
	assert.Empty(t, ValidateInstructionBody(runes))
}

// TestFrameInstructionDelivery_CapAssertion 上限断言（票 10 验收）：单条
// 9000 字符的正文连同固定说明合并后总长不超过 10000（system-design 第 6 节）。
func TestFrameInstructionDelivery_CapAssertion(t *testing.T) {
	body := strings.Repeat("字", InstructionBodyMaxChars)
	framed, taken := FrameInstructionDelivery([]string{body})
	require.Equal(t, 1, taken, "满额正文必须放得下")
	assert.LessOrEqual(t, len([]rune(framed)), InstructionDeliveryMaxChars,
		"固定说明加正文不超过 10000")
	assert.Contains(t, framed, body, "正文原样进合并文本")
	assert.Contains(t, framed, "指令", "固定说明在合并文本里")
}

// TestFrameInstructionDelivery_MergesInOrder 多条按序合并：条目编号与顺序
// 对应，固定说明只出现一次。
func TestFrameInstructionDelivery_MergesInOrder(t *testing.T) {
	framed, taken := FrameInstructionDelivery([]string{"先跑测试", "再补文档"})
	require.Equal(t, 2, taken)
	assert.Contains(t, framed, "先跑测试")
	assert.Contains(t, framed, "再补文档")
	assert.Less(t, strings.Index(framed, "先跑测试"), strings.Index(framed, "再补文档"),
		"顺序与入参一致")
	assert.Equal(t, 1, strings.Count(framed, instructionDeliveryHead), "固定说明只出现一次")
}

// TestFrameInstructionDelivery_OverflowLeavesRemainder 超过总上限放不下的
// 留到下次：只取放得下的前缀，取 0 条时合并文本为空。
func TestFrameInstructionDelivery_OverflowLeavesRemainder(t *testing.T) {
	chunk := strings.Repeat("字", 4000)
	framed, taken := FrameInstructionDelivery([]string{chunk, chunk, chunk})
	require.Equal(t, 2, taken, "第三条放不下：两条后已到 10000 上限附近")
	assert.LessOrEqual(t, len([]rune(framed)), InstructionDeliveryMaxChars)

	small := strings.Repeat("小", 100)
	framed, taken = FrameInstructionDelivery([]string{small, small, small})
	assert.Equal(t, 3, taken, "小正文全放得下")
	assert.LessOrEqual(t, len([]rune(framed)), InstructionDeliveryMaxChars)

	// 满额正文（9000）之后仍有余量：固定说明只占 10000 里的一小段。
	full := strings.Repeat("字", InstructionBodyMaxChars)
	framed, taken = FrameInstructionDelivery([]string{full, small})
	assert.Equal(t, 2, taken)
	assert.Contains(t, framed, small)
	assert.LessOrEqual(t, len([]rune(framed)), InstructionDeliveryMaxChars)

	// 防御：单条就超上限（创建入口保证不会发生）时一条也不取。
	huge := strings.Repeat("字", InstructionDeliveryMaxChars+1)
	framed, taken = FrameInstructionDelivery([]string{huge, small})
	assert.Equal(t, 0, taken)
	assert.Equal(t, "", framed)
}

// TestFrameInstructionDelivery_Empty 没有指令时合并文本为空。
func TestFrameInstructionDelivery_Empty(t *testing.T) {
	framed, taken := FrameInstructionDelivery(nil)
	assert.Equal(t, 0, taken)
	assert.Equal(t, "", framed)
	framed, taken = FrameInstructionDelivery([]string{})
	assert.Equal(t, 0, taken)
	assert.Equal(t, "", framed)
}

// TestIsInstructionTerminal 报告终态：queued 之外都是终态，终态不可再变
// （system-design 2.2）。
func TestIsInstructionTerminal(t *testing.T) {
	assert.False(t, IsInstructionTerminal(InstructionStatusQueued))
	for _, status := range []string{
		InstructionStatusDelivered, InstructionStatusCancelled, InstructionStatusExpired,
	} {
		assert.True(t, IsInstructionTerminal(status), "状态 %s 是终态", status)
	}
}

// TestAdditionalContextHookResponse_Encode 附带指令的 wire 形态逐字匹配
// api.md 第 4 节（spike FINDINGS S6 的回应形态）。
func TestAdditionalContextHookResponse_Encode(t *testing.T) {
	encoded, err := EncodeHookResponse(AdditionalContextHookResponse("请补上测试"))
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(encoded, &out))
	hookOut, ok := out["hookSpecificOutput"].(map[string]any)
	require.True(t, ok, "回应必须带 hookSpecificOutput: %s", encoded)
	assert.Equal(t, "UserPromptSubmit", hookOut["hookEventName"])
	assert.Equal(t, "请补上测试", hookOut["additionalContext"])
	assert.NotContains(t, out, "decision", "附带指令不携带决策字段（ADR-0004）")
}

// TestNewInstructionExpiresAt 有效期按属主设置：设置缺失或越界时按部署
// 默认值收紧到 §6 的取值范围。
func TestNewInstructionExpiresAt(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	at := InstructionExpiresAt(now, 72)
	assert.True(t, at.Equal(now.Add(72*time.Hour)), "默认 72 小时")

	at = InstructionExpiresAt(now, 1)
	assert.True(t, at.Equal(now.Add(1*time.Hour)), "设置的下限 1 小时")

	at = InstructionExpiresAt(now, 0)
	assert.True(t, at.Equal(now.Add(72*time.Hour)), "0 按部署默认值兜底")

	at = InstructionExpiresAt(now, 1000)
	assert.True(t, at.Equal(now.Add(720*time.Hour)), "超过上限收紧到 720 小时")
}
